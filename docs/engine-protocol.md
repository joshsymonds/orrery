# Engine protocol findings

This page records the stream-json protocol observed in a live recording against Claude Code 2.1.321. Each factual claim cites a fixture line as `internal/engine/capture/testdata/<file>:<line>`, with 1-based line numbers. Source claims cite the implementing symbols. Fixture values are sanitised: strings outside the allow-list read `redacted`, an unlisted number reads 0 and an unlisted boolean reads false (`capture.sanitiseRun.scalar`), and ids read like `uuid_1`.

The [step tools](#14-step-tools) below are the current harness interface. The proposed [delivery handoffs](delivery/interfaces.md) distinguish a model's constrained return from recorded facts and acceptance of the software. They do not change the general-purpose step protocol.

## Native Codex protocol

The native driver speaks newline-delimited JSON-RPC to `codex app-server --stdio`. The protocol was exercised against Codex 0.177.4 with a loopback Responses provider. The numbered recording sections below describe Claude Code.

- The holder owns the process and its ordered byte spool. The controller sends `initialize`, `initialized` and `thread/start` (or `thread/resume` with the saved native id). The node never repeats that exchange. The thread reply supplies the actual model and sandbox. A read-only launch must report `readOnly`.
- A cold resume sets `excludeTurns: true` so even a long conversation fits in the controller's handshake. When the launch carries owner prompts, the controller pages through `thread/items/list` before sending any of them. Turn summaries can omit messages added during a turn. Each page has a distinct holder write id. The holder keeps only user message receipts and the continuation cursor from these pages, since it cannot reclaim spool space during setup. An incomplete history read fails setup before any prompt is resent. Existing spools with inline turns remain readable.
- `turn/start` carries text, `clientUserMessageId`, the selected effort and any `outputSchema`. `turn/steer` carries the active turn id as `expectedTurnId`. `turn/interrupt` addresses that turn. The driver correlates responses, turn ids and user items to answer the corresponding Vada writes. A repeated `clientUserMessageId` can create a second turn: only the holder's applied write ids and durable delivery state protect replay. On cold resume, a matching user item in the native history also proves acceptance. The controller removes that write from the launch’s carried ids and records it as started before another attach can lose the proof to trimming. A final spool is read without writes.
- Native message deltas and completed items feed the same text, reasoning, tool and result events as a Claude conversation. A command, file change or MCP call carries a semantic action independent of its display name. Codex uses strict JSON Schema: closed objects and all fields required. The driver projects nested objects and arrays, including nullable ones, makes optional fields nullable on the wire and removes only omission markers. It carries free-form maps and unions of distinct non-null shapes as JSON text. A dynamic root travels inside a closed object with a single `result` field. The driver unwraps and decodes these values before validation. Vada validates the result against the original step schema. The final answer supplies the structured result of a schema turn; no Claude agent list or `StructuredOutput` tool is required.
- The driver recognizes command, file and permissions approvals and a single non-secret multiple-choice `requestUserInput`. Unsupported requests fail closed. A Codex tool confirmation for the configured `vada` MCP server may proceed only when it requests no form data. A step cannot elicit owner input through the conversation channel.
- Codex owns compaction and persists its checkpoint. `contextCompaction` and `thread/compacted` describe it to the driver. Native `thread/tokenUsage/updated` readings are cumulative; recording the same reading again after reconnect does not charge it again. `account/rateLimits/updated` describes native limits independently of gateway traffic.

### Native account identity (Codex 0.177.4)

The probed executable resolved to `codex-0.177.4` (`readlink -f "$(command -v codex)"`). Coverage here is the public [rust-v0.177.4 app-server protocol](https://github.com/openai/codex/tree/rust-v0.177.4/codex-rs/app-server-protocol) and offline shapes in `internal/engine/codex/testdata/account-0.177.4.json`, not a probe of a signed-in account. Under `schema/typescript/v2/`, `GetAccountResponse.ts` has a nullable top-level `userId`; `Account.ts` has a ChatGPT variant but no stable workspace ID. `AccountUpdatedNotification.ts` signals a change, and `AccountRateLimitsUpdatedNotification.ts` carries a sparse rolling snapshot, not a workspace ID. [src/protocol/v2/account.rs, lines 642–659](https://github.com/openai/codex/blob/rust-v0.177.4/codex-rs/app-server-protocol/src/protocol/v2/account.rs#L642-L659) adds the **experimental**, optional top-level `workspaceRouting.chatgptAccountId` to the read response. Enabling experimental fields does not guarantee routing is available.

Only a new native holder receiving the controller's `1.0.0+quota.1` client offer negotiates `experimentalApi` at initialization. After thread setup the holder itself can issue `account/read` with `refreshToken: false`, without waiting for it to proceed. Older hosts, holders and clients do not issue it. `account/updated` immediately invalidates the binding and starts a new read generation. Only the matching ChatGPT reply with **both** IDs supplies an opaque, domain-separated SHA-256 scope. A stable response without routing, API-key mode, missing fields, failure or a still-pending read leaves observations source-only. Email, workspace name, plan, machine, session and model are not identifiers for this purpose. Host spend accounts stay distinct.

The holder consumes private replies and change notifications before spooling, withholds unframed diagnostics that can echo them, and stamps each projected token or quota report with its own evidence. Offsets count only forwarded bytes. Replay, trimmed readoption and final drain use the stamp on that line or unknown, never today's login. `TestUsageSourcesCodexAccount`, `TestUsageSourcesHolderPrivacy` and `TestUsageSourcesNativeIngest` exercise this path without credentials.

## 1. Recording

The init line of the two-turns probe reports `claude_code_version` 2.1.321 and `model` `claude-haiku-5-5` (`internal/engine/capture/testdata/two-turns.out.ndjson:4`). The argument vector asks for the `haiku` alias (`capture.argv`), and the init line shows the resolved model name.

The recording was made by running `enginecapture record -raw DIR`, then `enginecapture sanitize -raw DIR -out DIR` (`capture.Main` and `capture.Main`). These two steps are not visible in the fixtures.

Each probe runs with a fixed argument vector (`capture.argv`). It includes `--input-format stream-json`, `--output-format stream-json`, `--include-partial-messages`, `--model haiku`, `--max-turns 2`, `--settings {"disableAllHooks":true}`, `--setting-sources ""`, `--strict-mcp-config`, `--mcp-config {"mcpServers":{}}`, and `--no-session-persistence`. The probe's permission mode and tool list are passed as `--permission-mode` and `--tools`. A probe that answers permission requests adds `--permission-prompt-tool stdio` (`capture.argv`). The child runs in a new empty directory (`capture.NewCommand`) and receives only the allow-listed environment names `HOME`, `PATH`, `USER`, `LANG`, `TERM`, `XDG_RUNTIME_DIR`, `XDG_CONFIG_HOME`, and `XDG_STATE_HOME` (`capture.envAllowed`). `HOME` is passed through as the recording machine has it, so each probe runs with the real home directory and user-level plugins, skills, agents and commands load. The init line lists entries under `agents`, `skills`, `plugins` and `slash_commands` (`internal/engine/capture/testdata/two-turns.out.ndjson:4`), but the fixture keeps one redacted entry per key (`capture.sanitiseRun.array`), so it shows neither how many entries loaded nor which of them are user-level.

The sanitiser keeps allow-listed values and replaces the rest. A string outside the allow-list becomes `redacted` (`capture.sanitiseRun.scalar`), as in `"text":"redacted"` (`internal/engine/capture/testdata/two-turns.in.ndjson:2`). A number outside the allow-list becomes 0 (`capture.sanitiseRun.scalar`), and a boolean outside it becomes false (`capture.sanitiseRun.scalar`). Each id becomes `<prefix>_<n>`, numbered from 1 for each probe (`capture.Sanitiser.sanitiseID`). One sanitiser serves every line of a probe (`capture.Sanitiser`), so the same id appears in the input and output files: `req_1` is in `internal/engine/capture/testdata/two-turns.in.ndjson:1` and `internal/engine/capture/testdata/two-turns.out.ndjson:1`. Keys of the answer object become `key_<n>` (`capture.sanitiseRun.object`), as in `key_2` at `internal/engine/capture/testdata/question.in.ndjson:3`. A line whose `type` is `rate_limit_event` is dropped (`capture.sanitiseDropped`). No fixture line carries that type.

Five further rules shape the values. An array whose elements no allow-list entry names keeps only its first element, and the rest are consumed unwritten (`capture.sanitiseRun.array`, with the named-element test at `capture.Sanitiser.namesElements`). Durations, `total_cost_usd` and the usage token counts are not on the allow-list (`capture.sanitiseAllowList`), so they read 0 (`capture.sanitiseRun.scalar`), as `"duration_api_ms":0` and `"total_cost_usd":0` do at `internal/engine/capture/testdata/two-turns.out.ndjson:13`. `num_turns` stays on the list (`capture.sanitiseAllowList`), so `"num_turns":1` at that same line is a recorded value. `credential_expires_at` is left out (`capture.sanitiseAllowList`), and the `account` object is written `{}` (`capture.sanitiseAllowList`), as at `internal/engine/capture/testdata/two-turns.out.ndjson:1`. Model and tool names are kept only from fixed lists (`capture.sanitiseKnownEntries`, checked at `capture.sanitiseRun.scalar`): the model `claude-haiku-5-5` and the tools `AskUserQuestion` and `Write`. So `"name":"AskUserQuestion"` at `internal/engine/capture/testdata/question.out.ndjson:22` is kept, and any other tool name reads `redacted`. `subagent_stats.by_type` is a data-keyed map (`capture.sanitiseAllowList`), so its keys become `key_<n>`; the fixtures write it `{}`, as at `internal/engine/capture/testdata/two-turns.out.ndjson:13`, and `modelUsage` in that line shows `key_1`.

To rerun the check, run `just engine-accept` (`justfile: engine-accept`), and pass `-keep DIR` to keep the raw output (the recipe forwards the arguments at `justfile: engine-accept`, and the flag is at `capture.cliAccept`). It runs `enginecapture accept`, which reruns the hooks-off probes live into a temporary directory and checks each probe's stdout (`capture.cliAccept` and `capture.cliAccept`). It then runs the real-settings probes with the owner's settings (`capture.cliAccept`, and the probes at `capture.SettingsProbes`). With `-keep DIR` the raw output goes into DIR, which is never removed. Accept writes no fixtures. The fixtures come from `record` and `sanitize`.

## 2. Handshake

Go opens every probe with an initialize request. Its body keys are camelCase. `supportedDialogKinds` is null, `hooks` is an empty object, and `systemPrompt` is an empty array (`internal/engine/capture/testdata/two-turns.in.ndjson:1`):

```json
{"type":"control_request","request_id":"req_1","request":{"subtype":"initialize","supportedDialogKinds":null,"hooks":{},"systemPrompt":[]}}
```

The CLI answers with a success `control_response` under the same request id, before any turn line (`internal/engine/capture/testdata/two-turns.out.ndjson:1`). Its `response.response` object holds `current_permission_mode`, here `default`. The sibling keys `pending_permission_requests` and `pending_user_dialog_requests` sit one level up, at `response.`, and both are empty arrays on that line. The reply's own keys mix spellings: snake_case such as `current_permission_mode` beside camelCase such as `argumentHint` and `displayName` on the same line, so a decoder reads each field by the spelling the fixture shows.

## 3. Turns

Go writes each prompt as a user envelope with a `uuid`. The first prompt has `uuid_1` (`internal/engine/capture/testdata/two-turns.in.ndjson:2`), and the second has `uuid_15` (`internal/engine/capture/testdata/two-turns.in.ndjson:3`):

```json
{"type":"user","message":{"role":"user","content":[{"type":"text","text":"redacted"}]},"uuid":"uuid_1"}
```

The CLI echoes that uuid as `command_uuid` in three `command_lifecycle` lines, with states `queued`, `started`, and `completed` (`internal/engine/capture/testdata/two-turns.out.ndjson:2`, `:3`, `:14`):

```json
{"type":"command_lifecycle","command_uuid":"uuid_1","state":"queued","uuid":"uuid_2","session_id":"session_1"}
```

The engine session sends each prompt under its write id, a random version-4 UUID, so the envelope's `uuid` is that write id (`session.Session.Prompt`; `enginehost.newWriteID`; `transport.Transport.SendUserMessageWithUUID`, `transport.RandomUUID`). The same uuid is also listed in `user_message_uuids` on the init, status, and result lines, each set to `["uuid_1"]` (`internal/engine/capture/testdata/two-turns.out.ndjson:4`, `:5`, `:13`). The session counts a prompt as unanswered from its send until a turn's result lists its uuid in `user_message_uuids` (`session.Session.Prompt`, `session.Session.answerPrompts`; `session.turnEnded`). A turn replayed at re-adoption does not count, since its answers are to prompts the earlier holder was sent (`session.Session.answerPrompts`). A re-adopted session also counts the owed prompts: the prompts the previous controller wrote to its holder that no later stored turn end answers (see [Reconcile at start](reference.md#lifecycle-rules)). They have no uuid in the session, so a turn that lists a uuid the session did not send lowers the owed count while it is above 0 (`session.ReadoptOptions.Owed`, `session.unansweredPrompts.answer`, `session.unansweredPrompts.count`). A session re-adopted from a holder one version older is retired once the unanswered count, owed prompts included, is zero and nothing else is open (`enginehost.Manager.retireLocked`).

Each turn emits, in order, a system init line, a system status line with `status` `requesting`, the stream events for `message_start`, `content_block_start` and `content_block_delta`, an assistant line, the stream events for `content_block_stop`, `message_delta` and `message_stop`, and a result line. The first turn spans lines 4 to 13 and the second spans lines 17 to 26 (`internal/engine/capture/testdata/two-turns.out.ndjson:4-13`, `:17-26`). All of them carry session `session_1`.

The second prompt's `queued` line is at line 15, after the first turn's result at line 13 (`internal/engine/capture/testdata/two-turns.out.ndjson:13`, `:15`). The input files carry no timing, so this output order is the only evidence in the recording for when prompt two was sent.

## 4. Interrupt

Go sends the interrupt as its own control request (`internal/engine/capture/testdata/interrupt.in.ndjson:3`). The output shows the first assistant text already streaming (`internal/engine/capture/testdata/interrupt.out.ndjson:6-8`) before the receipt arrives:

```json
{"type":"control_request","request_id":"req_2","request":{"subtype":"interrupt"}}
```

The receipt is a success `control_response` under the same id with body `{"still_queued":[]}` (`internal/engine/capture/testdata/interrupt.out.ndjson:9`).

The stream then carries a `user` line with text content (`internal/engine/capture/testdata/interrupt.out.ndjson:11`) and a `content_block_stop` (`:12`). The `message_stop` at line 14 has an `abandoned_blocks` object with two keys, `api_message_id` and `from_block_index`, as `{"api_message_id":"redacted","from_block_index":0}` (`internal/engine/capture/testdata/interrupt.out.ndjson:14`). The `from_block_index` value `0` is the sanitiser's 0 for an unlisted number (`capture.sanitiseRun.scalar`), not a recorded value, because `abandoned_blocks.from_block_index` is not on the allow-list. The result at line 15 has `subtype` `error_during_execution`, `is_error` true, `terminal_reason` `aborted_streaming`, and `num_turns` 2 (`internal/engine/capture/testdata/interrupt.out.ndjson:15`). The command lifecycle ends with state `cancelled` (`internal/engine/capture/testdata/interrupt.out.ndjson:16`).

## 5. Mode change

Go sets the mode with a `set_permission_mode` request (`internal/engine/capture/testdata/mode-change.in.ndjson:2`), whose `mode` is `acceptEdits`. The CLI replies with body `{"mode":"acceptEdits"}` (`internal/engine/capture/testdata/mode-change.out.ndjson:2`). A system status line follows with `permissionMode` `acceptEdits` and `status` null (`internal/engine/capture/testdata/mode-change.out.ndjson:3`).

The next init line reports `permissionMode` `acceptEdits` (`internal/engine/capture/testdata/mode-change.out.ndjson:6`). The probe's argument vector says `default` (`capture.Probes`), and the mode change is set in `capture.Probes`.

## 6. Question under bypass

The question probe runs with `--permission-mode bypassPermissions`, `--permission-prompt-tool stdio`, and one tool, `AskUserQuestion` (`capture.Probes`, `capture.argv`). Its init line reports `permissionMode` `bypassPermissions` (`internal/engine/capture/testdata/question.out.ndjson:4`).

The assistant's `tool_use` for `AskUserQuestion`, with id `toolu_1`, is at `internal/engine/capture/testdata/question.out.ndjson:22`. After it, the CLI sends a `can_use_tool` request (`internal/engine/capture/testdata/question.out.ndjson:23`). That request has `tool_name` `AskUserQuestion`, `request_id` `req_3`, and `requires_user_interaction` true. It arrives before the stream's `content_block_stop` (`internal/engine/capture/testdata/question.out.ndjson:24`).

Go answers under the same id `req_3` (`internal/engine/capture/testdata/question.in.ndjson:3`). The response has `subtype` success, and its body has `behavior` `allow` and an `updatedInput`. The `updatedInput` holds the `questions` array, with the same four fields as the request input (`header`, `multiSelect`, `options`, `question`), and an `answers` object with one entry. The fixture stores that entry's key as the sanitised `key_2`, so the recording does not show the key text. Go builds the entry from the request input: the key is the question's `question` text and the value is the `label` of the option chosen, here the first (`capture.decideQuestion`). The snippet below shows `multiSelect` as `false`, which is the sanitiser's value for an unlisted boolean (`capture.sanitiseRun.scalar`), not a recorded value. The `options` array is shown with one entry, its first, because the sanitiser keeps only the first element of an array that no allow-list entry names (`capture.sanitiseRun.array` and `capture.Sanitiser.namesElements`). The probe's prompt asks for exactly two options (`capture.Probes`), so the fixture cannot show whether the model offered a second.

```json
{"type":"control_response","response":{"subtype":"success","request_id":"req_3","response":{"behavior":"allow","updatedInput":{"answers":{"key_2":"redacted"},"questions":[{"question":"redacted","header":"redacted","options":[{"label":"redacted","description":"redacted"}],"multiSelect":false}]}}}}
```

The CLI then returns a `tool_result` for `toolu_1`, and its `tool_use_result` has the keys `answers` and `questions` (`internal/engine/capture/testdata/question.out.ndjson:27`). The turn ends with assistant text (`internal/engine/capture/testdata/question.out.ndjson:32`) and a result with `subtype` success, `is_error` false, and `terminal_reason` `completed` (`internal/engine/capture/testdata/question.out.ndjson:36`).

## 7. What reaches the host under bypass

In the question probe, the only `control_request` the CLI sends is the `AskUserQuestion` request at `internal/engine/capture/testdata/question.out.ndjson:23`. The probe's tool list holds only `AskUserQuestion` (`capture.Probes`), so no bypass probe used an ordinary tool. Whether ordinary tools prompt under bypass is answered by the real-settings probes in section 12.

## 8. Permission allowed under default

The `Write` tool is requested under default mode. The assistant's `tool_use` has input fields `file_path` and `content` (`internal/engine/capture/testdata/permission-allow.out.ndjson:15`), and a `message_stop` follows at line 18. The CLI then sends this `can_use_tool` request (`internal/engine/capture/testdata/permission-allow.out.ndjson:19`):

```json
{"type":"control_request","request_id":"req_3","request":{"subtype":"can_use_tool","tool_name":"Write","display_name":"Write","input":{"file_path":"redacted","content":"redacted"},"description":"redacted","permission_suggestions":[{"type":"setMode","mode":"acceptEdits","destination":"session"}],"tool_use_id":"toolu_1"}}
```

That request has no `requires_user_interaction` key. Go answers with `behavior` `allow` under `req_3` (`internal/engine/capture/testdata/permission-allow.in.ndjson:3`):

```json
{"type":"control_response","response":{"subtype":"success","request_id":"req_3","response":{"behavior":"allow","updatedInput":{"file_path":"redacted","content":"redacted"}}}}
```

The `updatedInput` has the same two fields as the request input. The fixture redacts their values, so the recording does not show whether the values changed.

The `tool_result` has no `is_error` key and carries a `tool_use_result` (`internal/engine/capture/testdata/permission-allow.out.ndjson:20`). The result at line 29 has `subtype` success, `is_error` false, and an empty `permission_denials` list (`internal/engine/capture/testdata/permission-allow.out.ndjson:29`).

## 9. Permission denied under default

The deny probe receives the same `can_use_tool` request for `Write`, with the same fields and no `requires_user_interaction` key (`internal/engine/capture/testdata/permission-deny.out.ndjson:19`). Go answers with `behavior` `deny` and a `message` (`internal/engine/capture/testdata/permission-deny.in.ndjson:3`):

```json
{"type":"control_response","response":{"subtype":"success","request_id":"req_3","response":{"behavior":"deny","message":"redacted"}}}
```

The `tool_result` has `is_error` true (`internal/engine/capture/testdata/permission-deny.out.ndjson:20`). The model continues: it produces a thinking block and then text (`internal/engine/capture/testdata/permission-deny.out.ndjson:29-44`). The result at line 48 has `subtype` success and one `permission_denials` entry, for `Write` (`internal/engine/capture/testdata/permission-deny.out.ndjson:48`).

## 10. Requests Go could not answer

This recording has none. Every request in it received a response under the same id:

- Go's `initialize` (`req_1`) is answered in each probe's output, on line 1 (`internal/engine/capture/testdata/two-turns.out.ndjson:1`, and the same line in the other five out files).
- Go's `set_permission_mode` (`req_2`) is answered at `internal/engine/capture/testdata/mode-change.out.ndjson:2`.
- Go's `interrupt` (`req_2`) is answered at `internal/engine/capture/testdata/interrupt.out.ndjson:9`.
- The CLI's `can_use_tool` requests (`req_3`) are answered in the input files at `internal/engine/capture/testdata/permission-allow.in.ndjson:3`, `internal/engine/capture/testdata/permission-deny.in.ndjson:3`, and `internal/engine/capture/testdata/question.in.ndjson:3`. Their requests are at `internal/engine/capture/testdata/permission-allow.out.ndjson:19`, `internal/engine/capture/testdata/permission-deny.out.ndjson:19`, and `internal/engine/capture/testdata/question.out.ndjson:23`.

## 11. Host notes

Control requests share the stream with events, so a host reads both from one stream. Write's `can_use_tool` arrives after `message_stop` (`internal/engine/capture/testdata/permission-allow.out.ndjson:18`, `:19`). AskUserQuestion's `can_use_tool` arrives before `content_block_stop` (`internal/engine/capture/testdata/question.out.ndjson:23`, `:24`).

The CLI chooses request ids and the host must echo them. The CLI's `req_3` at `internal/engine/capture/testdata/question.out.ndjson:23` is answered with `req_3` at `internal/engine/capture/testdata/question.in.ndjson:3`.

`vadad --sessions` hosts each headless session as a manager, a recorder and a writer. The rules they follow are stated in [Headless sessions](reference.md#headless-sessions) of the reference, and this section names the code that applies them.

The manager (`internal/enginehost/manager.go`) owns the live sessions. A start or resume is refused only once the manager is closed, and the session leaves the live set when its pump ends (`enginehost.Manager.checkOpen`, `enginehost.Manager.pump`). `launchLive` starts the process through the login shell, with `bypassPermissions` and `--permission-prompt-tool stdio` (`enginehost.Manager.launchLive`, `holderhost.PermissionMode`, `session.Command`). Each live session has one pump goroutine. The pump is the only reader of the session's events and the only user of its recorder (`enginehost.Manager.pump`). For each event it first calls `noteEvent`, which tracks the running turn, the open requests, the background tasks and the exit (`enginehost.Manager.recordLine`, `enginehost.Manager.noteEvent`). A pump that records an event queues its ops in order through the writer, and then sends any notice the event calls for (`enginehost.Manager.recordLine`).

The recorder (`internal/enginehost/record.go`) turns each event into store ops. It holds the unfinished text of each streaming block in memory, and each delta writes that text to the `engine_text` table (`enginehost.recorder.ops`, `enginehost.recorder.delta`). A finished block writes `engine_block`, and in the same batch removes its unfinished row (`enginehost.recorder.block`). A request that the session did not refuse writes `engine_request` and the `waiting` state with its question (`enginehost.recorder.request`, `enginehost.requestQuestion`). A turn end writes `engine_turn_ended` and the `done` state (`enginehost.recorder.ops`). An exit writes `stopped` for a clean exit, and `failed` with the reason otherwise (`enginehost.exitChanges`, `enginehost.exitFailure`).

The writer (`internal/enginehost/writer.go`) is the one goroutine that stores engine ops. Each time a `Put`, `Commit` or `CommitAll` wakes it, and when its retry timer, 100 ms by default, fires, it sends every queued op of every session to `ApplyEngine` in one transaction (`enginehost.defaultRetry`, `enginehost.Writer.Run`, `enginehost.Writer.flush`). A transaction that fails on an `EngineSet` for a session whose row is gone drops that op with a warning, fails its `Commit`, and sends the rest of the batch again within the same tick (`enginehost.Writer.flush`). Any other failure keeps all of its ops queued, in order, for the next tick (`enginehost.Writer.flush`). A session may have 256 queued non-text ops that are not yet stored, and a `Put` beyond that waits (`enginehost.defaultLimit`, `enginehost.Writer.waitForRoom`). Text ops for one block replace the queued text op of that block (`enginehost.Writer.coalesceLocked`). `Commit` returns once its ops are stored (`enginehost.Writer.Commit`).

A pump's notices are posted once their event's ops are queued; the notices of `Commit` writes (interrupted, reconcile, a failed start or resume) are posted after the write is stored. `Notify` posts the desk notice and hands the Web Push to the notice record before it returns (`internal/enginehost/notify.go`). Web Push uses `boundedPayload`, which adds the `session` key when the notice names a session (`push.boundedPayload`).

The rules, as the code applies them, are these. Each has a file and line where it is decided:

- Start records the row `working` before it spawns the process, and records `failed` when the spawn or the first prompt fails (`enginehost.Manager.start`).
- A Say to a session that is not live resumes it from its row, with the row's Claude session when it has one (`enginehost.Manager.say`, `enginehost.Manager.resume`). A Say to a live session is written at once whatever the session is doing, with no turn interrupted, and an open request is declined first (`enginehost.Manager.deliver`, `enginehost.Manager.decide`). The rules are stated in [Claude's queue](reference.md#claudes-queue) of the reference.
- Claude's queue: each owner prompt is stored with its prompt id and a `queued` state in the write that records the prompt (`enginehost.Manager.decide`, `enginehost.Manager.record`). Each `command_lifecycle` report of Claude is stored as the prompt's state by write id, and a `canceled` or `discarded` report after `started` is ignored (`enginehost.recorder.ops`, `store.EnginePromptState`). When the process ends by itself, through a stop, or through a close without a holder scope, every prompt Claude had not started is stored `discarded` (`store.EnginePromptsDiscard`, `enginehost.Manager.recordStopped`, `enginehost.Manager.recordClosed`).
- Recorded Say: a `Say` succeeds once its message is recorded. A transmit that fails after the record records the session `failed` with its notice and leaves the message owed, so the session's next launch writes it (`enginehost.Manager.saySend`, `enginehost.Manager.failSend`). A `Say` with a `prompt_id` that an `engine_prompt` event already carries sends nothing and succeeds (`enginehost.Manager.Say`, `store.Store.EnginePromptSent`). A step's send whose transmit fails after the record keeps its error for later calls with the same key, while `vadad` runs (`enginehost.Manager.execute`).
- Idle stop: each session that has not been busy for `defaultIdleAfter`, 10 minutes, is stopped at its own deadline, the time it turned not busy plus 10 minutes by the manager's clock. The session's idle timer is armed when it turns not busy (`enginehost.Manager.updateIdleLocked`, `enginehost.Manager.armIdleLocked`, through `enginehost.Config.AfterFunc`), and turning busy, exiting or leaving the live set stops it. The timer hands its deadline to `enginehost.Manager.RunIdle`, which runs `checkIdle`, so no check runs between deadlines. The stop records nothing, because the pump does not record an exit of a session it stops for idleness (`enginehost.Manager.noteEvent`).
- Stop: the stop signal is `SIGINT` to the process group, and `SIGKILL` after 2 seconds (`proc.defaultStopTimeout`, `proc.Process.stop`). `Stop` then records `stopped` unless the exit already recorded a state (`enginehost.Manager.Stop`, `enginehost.Manager.recordStopped`).
- Failed on death: an exit with an error is recorded `failed`, with the errors and the last stderr line as the reason (`enginehost.exitFailure`, `enginehost.exitChanges`).
- Shutdown: `Close` stops each live session, records each running turn `interrupted` with the reason `vadad stopped during the turn`, and waits for the pumps (`enginehost.Manager.Close`, `enginehost.Manager.recordStopped`). `sessionHost.shutdown` calls it (`cmd/vadad.sessionHost.shutdown`), and `sessionHost.stop` calls `shutdown` after the session socket has stopped (`cmd/vadad.sessionHost.stop`), which `serve` calls at `cmd/vadad.shutdownServe`.
- Reconcile at start: `Reconcile` clears the unfinished text of each row with no pump in this manager, and records each `working` or `waiting` row `interrupted` with the reason `vadad restarted during the turn` (`enginehost.restartedReason`, `enginehost.Manager.Reconcile`). A session whose pump in this manager still runs, live or retired, is left to that pump, with its row and its holder (`enginehost.Manager.Reconcile`, `enginehost.Manager.pendingRows`, `enginehost.Manager.reconcileHolders`). A `working` engine row whose session has a Claude id, and whose last prompt is not `Resume working.`, is then resumed instead: `Say` sends it `Resume working.`, and its owner gets one notice, `vadad restarted during the turn; resumed it`, in place of the interruption's. The row is `working` again and keeps the reason (`enginehost.resumePrompt`, `enginehost.resumedBody`, `enginehost.Manager.resumeOrNotify`, `enginehost.Manager.resumable`, `enginehost.Manager.resumeInterrupted`). A `waiting` row, a row with no Claude id, a row whose last prompt is already `Resume working.`, and a resume refused before it starts a process stay `interrupted`, with the reason and notice above. A resume whose spawn or send fails is recorded `failed` with its own notice. `vadad` calls it before the session socket serves (`cmd/vadad.startSessions`, `cmd/vadad.sessionHost.reconcile`).
- Notices: `notifies` allows `waiting`, `done`, `failed` and `interrupted` only (`enginehost.notifies`). A turn that was interrupted sends no notice at its end (`enginehost.eventNotice`).
- Retention: `SyncServer` does not prune; only the tidy's prune does (`store.Store.Prune`). The prune reads the live engine session ids from the function that `vadad` sets to the manager's `Live` (`store.Store.SetEngineLive`, `cmd/vadad.startSessions`). It reads the engine rows with no event at or after the 14-day cutoff, and not live, once, and then deletes them by id in batches. Each batch reads the live ids again and deletes its rows of unfinished text and its `sessions` rows, each statement re-checking the cutoff and the live ids in its own SQL. So a session that is not live and has no event for 14 days loses its row, and one that gained an event or became live after the read keeps it (`internal/store/queries.sql: ListStaleEngineSessionIDs`, `internal/store/queries.sql: DeleteStaleEngineText`, `internal/store/queries.sql: DeleteStaleEngineSessions`).
- Errors on the session socket: `commandError` maps each error to its Connect code, and maps `ErrUnknownPrompt` to `failed_precondition` (`enginehost.commandError`).
- Control replies: `session.Session.CancelQueued` sends a `cancel_async_message` control request naming the message's write id as `message_uuid`, and `session.Session.InterruptCancelQueued` sends an `interrupt` with `cancel_queued` true. Each request has a random `vada-` request id, and the session routes the reply to its waiting call by that id (`session.Session.controlCall`, `session.Session.routeControlReply`). The reply to `cancel_async_message` is `{cancelled: bool}`. The reply to an `interrupt` with `cancel_queued` is `{still_queued, cancelled: [uuid]}`, and the session reads `cancelled` alone (`session.Session.InterruptCancelQueued`). A reply with the subtype `error` is returned to its call as an error (`session.Session.routeControlReply`).

## 12. What the real-settings probes showed

The recorded run was on 2026-11-10 on the owner's host, with Claude Code 2.1.321. `just engine-accept -keep DIR` exited 0. An earlier run that day failed on a probe defect (see Resume below), fixed before the recorded run. No output of either run is committed, so the values below are shapes with invented values, not recorded output.

### How the probes start

`enginecapture accept` runs the hooks-off probes, then five real-settings probes with the owner's settings: the guard, the resume pair (resume-plant and resume-ask, counted as one), interrupt-prompt, bypass-tool and background (`capture.SettingsProbes`, SettingsProbes). All of them run in `bypassPermissions`.

Each one starts through the owner's login shell from a bare environment (`capture.DaemonCommand`, DaemonCommand). The argument vector is `<shell> -l -c 'exec "$@"' vada-probe <claude> <claude args>` (`capture.DaemonCommand`). The environment holds only PATH (the tmux and claude package directories, as configured for `vadad.service`), HOME, USER, LANG, XDG_RUNTIME_DIR, and VADA_SUMMARIZER=1 (`capture.DaemonCommand`), which keeps Vada's own hook silent. The claude arguments drop `--settings` and `--setting-sources`, so the owner's settings, hooks and plugins load. MCP servers stay off (`--strict-mcp-config` with an empty config).

If the guard misses in the login form, accept retries it once without `-l` and continues in the form the guard passed in. If neither form refuses, it stops (`capture.cliSettingsSet.runProbes`, runProbes). In the recorded run the login form refused, so the fallback did not run.

`accept -keep DIR` keeps the raw output in DIR (`capture.cliAccept`), and the recipe forwards arguments (`justfile: engine-accept`). Raw output of live runs is kept outside the repository.

### Did the guard run, and what does a refusal look like

Yes, in the login form. The tool call never ran. The stream shows the refusal as the tool's result:

```json
{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_example1","is_error":true,"content":"PreToolUse:Bash hook error: `git stash drop/clear` is blocked by the destructive-command guard: it is irreversible and has no git or checkpoint to undo it. If the user explicitly wants this, ..."}]}}
```

The model then replies in text, and the result line has `subtype` success, `is_error` false, and one `permission_denials` entry: `{"tool_name":"Bash","tool_use_id":"toolu_example1","tool_input":{"command":"<the command>","description":"<text>"}}`. No `can_use_tool` request reaches the host for it. The probe passes only on the guard's own reason text (`capture.GuardRefusal`, GuardRefusal), never on git's error.

### Do hook events appear in the stream

Yes, but only with `--include-hook-events`, which the guard probe alone passes. Each hook run is a pair of system lines:

```json
{"type":"system","subtype":"hook_started","hook_id":"hook_example1","hook_name":"PreToolUse:Bash","hook_event":"PreToolUse","session_id":"session_example","uuid":"uuid_example1"}
{"type":"system","subtype":"hook_response","hook_id":"hook_example1","hook_name":"PreToolUse:Bash","hook_event":"PreToolUse","exit_code":0,"outcome":"success","output":"...","stdout":"...","stderr":"","session_id":"session_example","uuid":"uuid_example2"}
```

Hook pairs appear for `UserPromptSubmit` (before the init line), for `PreToolUse:Bash` (three hooks start together for one Bash call; their responses can arrive after `message_stop`), and for `Stop` (two hooks, after the last `message_stop` and before the result). The guard's refusal is visible there too: its `hook_response` has `exit_code` 0, `outcome` success, and an `output` holding the guard's JSON `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"..."}}`. A refusal is a successful hook run whose output denies. It is not a hook failure, although the `tool_result` text begins `PreToolUse:Bash hook error:`; the guard's own label in that text (`` `git stash drop/clear` ``) names its rule, not the command it saw.

Without the flag, the other probes show no hook lines at all, with one exception: the resumed process printed a `hook_started`/`hook_response` pair for `SessionStart:resume` as its first two lines, before the initialize response.

### Does resume work, and does the id change

Yes. A second process started with `--resume <id>` in the first process's directory (persistence on) answered with the word the first one planted. Its init line carried the same `session_id` as the first process, so the id does not change.

Defect found and fixed on the way: the runner used to number prompt uuids from `...0001` in every process. A resumed session that already holds a prompt uuid treats a new prompt with that uuid as done. It printed only `{"type":"command_lifecycle","command_uuid":"<the reused uuid>","state":"completed",...}`, with no queued or started state, no init and no turn, and the process waited. A host must never reuse a uuid within a session. The runner now numbers a resuming probe's uuids from a separate range (`capture.runResumeUUIDFormat`).

### What follows an interrupt

The process lives and answers. The interrupt receipt is a `control_response` with success and `{"still_queued":[]}`. A `user` line carries the text `[Request interrupted by user]`. The result is `error_during_execution`, with `is_error` true and `terminal_reason` `aborted_streaming`, and the command_lifecycle state is `cancelled`. The next prompt then goes `queued`, `started`, a new init line, the turn, and a result `success`.

### Does an ordinary tool ask under bypass

No. With `--permission-mode bypassPermissions` and `--permission-prompt-tool stdio`, Bash running `git --version` sent no `can_use_tool` request. The tool simply ran (`tool_result` with `is_error` false), and the result was `success` with empty `permission_denials`. Together with section 7 of this page, under bypass only AskUserQuestion reached the host.

### What marks a live background task

Prompted to start `sleep 20` with `run_in_background: true`:

- The tool_use input carries `"run_in_background":true`.
- `{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"task_example","run_id":"run_example","task_type":"local_bash","description":"<text>"}],...}` arrives, then `{"type":"system","subtype":"task_started","task_id":"task_example","run_id":"run_example","task_type":"local_bash","description":"<text>","is_backgrounded":true,"tool_use_id":"toolu_example2",...}`.
- The tool_result text says the command is running in the background, with its id and an output file under claude's own temp directory.
- The turn ends normally: result `success`, `result_index` 0, `queued_turn_count` 0. Nothing in the result names the live task, and command_lifecycle is `completed`.
- While the task lives (stdin kept open), no lines arrive.
- When it ends, `task_updated` arrives with `"patch":{"status":"completed","end_time":<ms>}`, then `task_notification` with `task_id`, `run_id`, `tool_use_id`, `status` completed, `summary`, and `output_file`, then `background_tasks_changed` with `"tasks":[]`.
- Claude then starts a turn by itself: a new init line, a status line `requesting` with no `user_message_uuids`, the stream, and a result `success` with `result_index` 1 and `"origin":{"kind":"task-notification","producer":"session-task","runId":"run_example"}`. No command_lifecycle lines belong to that turn.

So the live-task marker is the non-empty `tasks` list in `background_tasks_changed` (with `task_started`). The empty list marks the end.

An interrupt between turns stops a background agent. Probed live on Claude Code 2.1.321 with `claude-haiku-5-5`: a turn launched an Agent with `run_in_background` whose subagent ran a 45-second foreground Bash command, and ended (`result_index` 0) while the agent ran. Ten seconds later, with no turn running, a plain `{"subtype":"interrupt"}` control request got `task_updated` with `"patch":{"status":"killed"}`, `task_notification` with status `stopped`, `background_tasks_changed` with `"tasks":[]`, and a `success` control response with `still_queued` empty. Claude started no turn after it in the next 45 seconds. When an agent ends by itself instead, claude starts its task-notification turn at once, as above. The probe output is not committed; `enginehost.Manager.releaseHeld` relies on the finding.

A pane's Claude, which runs with no stream-json, records the same wait in its session registry and transcript instead. Claude Code 2.1.321's own code, not a probe, writes the registry entry's `status` as `busy` while a turn runs or while a non-terminal task of type `local_agent`, `remote_agent`, `in_process_teammate` or `local_workflow` is listed, other than an idle teammate or a long-running remote agent, and a `local_bash` task never counts. Its transcript ends the turn with an assistant line whose `stop_reason` is `end_turn` (or `stop_sequence` on a synthetic line), records the launch as the Agent call's tool_result `Async agent launched successfully`, and records the task's end as a `queue-operation` `enqueue` line and a prompt line whose text opens with `<task-notification>`, naming the `task-id` and `tool-use-id`, which starts the next turn. So a `busy` entry whose transcript shows its turn ended is a pane held by such a task (see [Pane state](reference.md#1-pane-state); `state.held`, `panetranscript.Turn.TurnEnd`).

## 13. Forced returns

The findings of this section come from live probes on Claude Code 2.1.321 with `claude-haiku-5-5`. The probe output is not committed, so these findings cite the code that relies on each one, not fixture lines. A step's structured return depends on them (see [Step lifecycle](reference.md#step-lifecycle) of the reference).

- **Structured output.** A `result` carries `structured_output` when the session runs with `--json-schema` and `StructuredOutput` is among its tools. The step engine passes `--json-schema` (`session.Command`). It reads a result's `structured_output` into the turn's end, which is nil when the field is absent or `null` (`session.translator.variantEvents`, `session.structuredOutput`).
- **Repeated forcing.** A second user message after a forced return gets another forced return. `--resume` with the same flags is forced too. The step loop sends its second message through `Continue` (`enginehost.stepRun.retry`), and a respawn resumes with the step's agent and schema flags (`enginehost.Manager.respawnStep`, `session.Command`).
- **Agent settings.** `--agent` applies the agent's model, tools and body. The effort is not visible in the init line, so this section cannot confirm the effort an agent runs at. The step engine adds `--agent` with `--strict-mcp-config` (`session.Command`) and passes no `--model`, so the model comes from the agent.
- **The `StructuredOutput` tool.** An agent whose `tools:` allowlist omits `StructuredOutput` gets no `StructuredOutput` tool. Its turns then return text, with `structured_output` null. `--allowedTools` does not restore the tool, so such an agent must list `StructuredOutput` in `tools:`. An agent that uses `disallowedTools` keeps the tool.

What the step engine does with a null return: the value is nil. A turn that ended in error with a null return fails the `turn` check in place of the schema check, with its terminal reason and its error text as the detail, the turn's `session.TurnEnded.Error` or, when it has none, its result text (`enginehost.firstCheck`, `enginehost.turnErrorText`; see **Checks** under [Step lifecycle](reference.md#step-lifecycle)). Any other null return fails the schema check with `$: missing return value` (`enginehost.stepRun.turnEnded`, `enginehost.stepRun.checkReturn`, `enginehost.validateReturn`). Either failure is sent back like any other failed check. A step whose agent never forces a return ends `checks_failed` at its second null return, which repeats the round sent back before it, and a second error turn with the same terminal reason repeats the round the same way, since the check's repeat line names only that reason (`enginehost.checkLines`; see [Send-back](reference.md#step-lifecycle)).

**Refused prompt.** Claude Code refuses a prompt as too long before a turn does any work with two lines: its own assistant message, whose text is `Prompt is too long` and whose error is `invalid_request`, then a `result` with `is_error` true and `terminal_reason` `blocking_limit` or `prompt_too_long`. The step engine reads the error into the message's blocks as their `APIError` and the terminal reason into the turn's end (`session.Block`, `session.TurnEnded`). A turn that ends so before any work fails the step with fault `prompt`, and is no round (`enginehost.stepRun.promptRefused`; see **Refused prompt** under [Step lifecycle](reference.md#step-lifecycle)). The engine's test double plays the refusal as `REFUSED`, with `blocking_limit`, and `REFUSEDPTL`, with `prompt_too_long`, in `internal/enginehost/testdata/fakeclaude.sh`.

A return is taken from a turn that ends with no awaited background task live, and from a turn that ends while one is live only when its structured return has the step's `done_value` as its `status`. An awaited task runs a model, its `task_type` ending in `agent`, `workflow` or `teammate`, as `local_agent`, `remote_agent`, `local_workflow` and `in_process_teammate` do (`enginehost.awaitedTaskType`), or is a command a top-level Bash call ran in the background: a `local_bash` task whose `task_started` carries the `tool_use_id` of a `Bash` tool_use of the turn (`enginehost.liveSession.noteTaskStarted`, `enginehost.liveSession.awaitsCommand`). The manager tracks the live background tasks of a session and hands a turn's end over when no awaited task is live or when the turn's return is done. Any other turn end under a live awaited task waits, so a not-done return is not read while such a task stays listed (`enginehost.Manager.noteEvent`; `enginehost.stepRun.Done`; `enginehost.StepObserver.Done`). Any other shell task waits on nothing. In Claude Code 2.1.321's own code, not a probe, a Monitor's command watch is a `local_bash` task of kind `monitor`, so it is listed as a background Bash command is and told apart only by the tool call that started it, and claude keeps a `-p` session open while any task runs, so a watch that never ends, such as `tail -f`, would hold a step open with its return in hand. The turn's return is handed over instead, and the step's stop at its end ends the watch (`enginehost.stepRun.finish`). The markers of a live task are in [What marks a live background task](#what-marks-a-live-background-task).

**Return validation.** The stored caller schema identifies what the step must return across restarts. Configured Claude seats mark qualifying closed `StructuredOutput` schemas strict. The gateway budgets at most 24 optional properties and 16 array-valued type declarations. Native Codex restores omissions before the controller checks branch-specific fields. An omitted field and an explicit empty list can have different effects.

## 14. Step tools

`vada [--socket PATH] mcp` serves the table of tools (see **The one table** below) as an MCP server on stdin and stdout, and `vada [--socket PATH] mcp --step` serves its step tools with the step instructions. Either serves until stdin closes and exits 0, or exits 1 when the session ends on an error, such as an oversized message (see [Protocol](#protocol)). Any argument other than `--step` exits 2. A delivery session is served other tools (see [Delivery tools](#delivery-tools)), and the rest of this section describes every other caller. The transport is stdio only, so the process opens no listener and holds no database. It is a client of the `vada.engine.v1.Steps` service (`proto/vada/engine/v1/step.proto: Steps`) and of the `vada.engine.v1.Crons` service (`proto/vada/engine/v1/cron.proto: Crons`) on `sessions.sock`, the socket beside the daemon socket (`protocol.SessionSocketPath`; `cmd/vadad.startSessions`). Each step tool call makes one `Steps` RPC: `step_start` calls `StartStep`, `step_status` calls `StepStatus`, `step_result` calls `ReadStepResult`, `step_check` calls `ReadStepCheck`, `step_list` calls `ListSteps` with an empty request, `step_stop` calls `StopStep` and `step_resume` calls `ResumeStep` (`stepmcp.stepTools`; the handlers call them at `stepmcp.startHandler`, `stepmcp.statusHandler`, `stepmcp.stepResultHandler`, `stepmcp.stepCheckHandler`, `stepmcp.stepListHandler`, `stepmcp.stopHandler` and `stepmcp.resumeHandler`). Each cron tool call makes one `Crons` RPC, `CronCall`: `cron_list` makes it with the tool name `CronList` and `cron_delete` with `CronDelete` (`stepmcp.cronTools`). `model_list` combines the controller’s `ListStepModels` reply with the local provider catalogs. `cmd/vada.newToolTable` builds the table. `vada mcp` serves `stepmcp.Table.Server`, and `vada mcp --step` serves `stepmcp.Table.StepServer` (`cmd/vada.runMCP`).

**The one table.** `stepmcp.NewTable` builds the one set of tools that `vada` serves, `stepmcp.Table`, from the Steps client and the options that set the others (`stepmcp.NewTable`, `stepmcp.sortedTable`). It holds the tools, in name order, and two tools that share a name are an error (`stepmcp.sortedTable`; `TestToolsListMatchesTheBaseFixture`). `stepmcp.Table.Tools` lists them, and `stepmcp.Table.Lookup` finds a tool by name. `stepmcp.Table.Call` resolves the name and delegates to `stepmcp.Tool.Call`, which takes a JSON object and passes empty arguments to the handler as `{}`. A name that no tool has is an error wrapping `stepmcp.ErrUnknownTool`, and arguments that are not a JSON object are an error wrapping `stepmcp.ErrBadArguments`. Neither runs a handler. A handler's error is the result, with its text and `IsError` set (`stepmcp.Table.Call`, `stepmcp.toolFailure`). The server `vada mcp` serves is `stepmcp.Table.Server`. `stepmcp.Table.StepServer` serves the tools marked `Step`, including the step tools, `model_list`, Goal tools and available [session wakes](reference.md#session-wakes) (`stepmcp.Table.StepServer`, `stepmcp.Tool`, `stepmcp.stepInstructions`).

**`vada tool`.** `vada [--socket PATH] tool NAME` runs the table's tool `NAME` with its arguments as one JSON object on stdin, where empty stdin is `{}`, and prints the tool's result text on stdout, with a newline. It resolves the name before reading stdin, then calls the resolved tool through `stepmcp.Tool.Call` on the session socket beside the daemon socket (`cmd/vada.runTool`, `cmd/vada.callTool`, `cmd/vada.newToolTable`). `vada tool --help` prints each tool's name and description, a tab between them, in the order `tools/list` gives them. `vada tool NAME --help` prints the tool's description and its input schema as indented JSON (`cmd/vada.listTools`, `cmd/vada.printToolHelp`). The exits are these. `0` on success. `1` when the tool answers with an error, whose text goes to stderr, such as a refusal or a daemon that cannot be reached (`cmd/vada.callTool`). `2` for a usage error, which ends `vada tool --help` lists the tools: no `NAME`, a `NAME` that no tool has, stdin that is not a JSON object, or an argument after `NAME` other than `--help` (`cmd/vada.toolUsagef`, `cmd/vada.runTool`, `stepmcp.ErrBadArguments`).

The clients that the table and its commands use send the caller headers of the session they run in. `stepmcp.CallerInterceptor` stamps every unary request of each of them: the clients that `cmd/vada.newToolTable` builds for `vada tool` and `vada mcp`, and the Crons client that `cmd/vada.runHook` builds for `vada hook cron`. A session that Vada started, which carries `VADA_SESSION`, sends `Vada-Session` with that value. Otherwise a session in tmux sends `Vada-Tmux` and `Vada-Tmux-Pane` with its `TMUX` and `TMUX_PANE`, when both are set. Any other call carries no caller header (`stepmcp.CallerInterceptor`, `stepmcp.stampCaller`; `protocol.HeaderSession`, `protocol.HeaderTmux`, `protocol.HeaderTmuxPane`). `vadad` reads these headers to store the session that starts each step as the step's caller (see [Steps](reference.md#steps)), and to list the steps a session started (`enginehost.stepService.ListSteps`).

The package imports the connect client, the generated service stubs and protobuf's JSON encoding, and its server imports the go-sdk MCP packages. It imports no database or listener package (`internal/stepmcp/tools.go: import`; `internal/stepmcp/server.go: import`). The step rows live in the daemon, so a result a caller lost in transit is still in its row (`proto/vada/engine/v1/step.proto: Steps.StepStatus`, `proto/vada/engine/v1/step.proto: Step.result`).

### Protocol

The server runs on the official MCP Go SDK, go-sdk v1.8.0 (`go.mod: require github.com/modelcontextprotocol/go-sdk`). Citations to `go-sdk v1.8.0` name its files, and the others name this repository.

- Messages are newline-delimited JSON-RPC 2.0 (`go-sdk v1.8.0 mcp.IOTransport`; `stepmcp.Server.Serve`). The server reports the `tools` capability alone, with `listChanged` omitted, and the server name `vada` with version `1` (`stepmcp.Server.sdk`; `go-sdk v1.8.0 mcp.Server.capabilities`; `TestInitializeNamesTheServerAndAdvertisesOnlyTools`).
- **Revision.** In an `initialize` request, the server answers the revision the client requests when it is `2025-11-25`, `2025-06-18`, `2025-03-26` or `2024-11-05`. Any other revision, `2026-07-28` included, gets `2025-11-25`, and the server does not refuse the `initialize` request for it (`go-sdk v1.8.0 mcp.supportedProtocolVersions`, `go-sdk v1.8.0 mcp.negotiatedVersion`; `go-sdk v1.8.0 mcp.NewServer`, `go-sdk v1.8.0 mcp.ServerSession.initialize`; `TestInitializeNamesTheServerAndAdvertisesOnlyTools`).
- **Per-request revision.** go-sdk v1.8.0 also serves the sessionless protocol of revision `2026-07-28`, which Vada does not turn off. A call whose params `_meta` carries `io.modelcontextprotocol/protocolVersion` of `2026-07-28` or later and a valid `io.modelcontextprotocol/clientCapabilities` takes the per-request path and is served without `initialize`; such a call with missing or invalid capabilities is refused with `-32602`; the server takes that call's revision and capabilities as the session's when none is set. On that path `initialize` and `ping` are refused with `-32601` and the text `"<method>" is not supported in the new protocol`, and a revision the server does not support is refused with the SDK's unsupported-version error (`go-sdk v1.8.0 mcp.validateRequestMeta`; `go-sdk v1.8.0 mcp.MetaKeyProtocolVersion`, `go-sdk v1.8.0 mcp.MetaKeyClientCapabilities`; `go-sdk v1.8.0 mcp.ServerSession.handle`).
- **Ping.** Off the per-request path, `ping` gets an empty result, `{}`, before and after `initialize` (`go-sdk v1.8.0 mcp.serverMethodInfos`, `go-sdk v1.8.0 mcp.ServerSession.handle`, `go-sdk v1.8.0 mcp.ServerSession.ping`; `TestPingGetsAnEmptyResultBeforeAndAfterInitialize`).
- **Before initialize.** Off the per-request path, a `tools/list` or `tools/call` sent before the `initialize` request is refused with JSON-RPC error code `0` and the text `method "tools/list" is invalid during session initialization`, naming the method. Calls are accepted from the `initialize` request on, not at `notifications/initialized` (`go-sdk v1.8.0 mcp.ServerSession.handle`; `go-sdk v1.8.0 jsonrpc2.toWireError`).
- **Cancellation.** A `notifications/cancelled` gets no reply. It cancels the request it names, and its effect depends on the tool that request calls (`go-sdk v1.8.0 mcp.canceller.Preempt`; `go-sdk v1.8.0 jsonrpc2.Connection.Cancel`; `go-sdk v1.8.0 mcp.serverMethodInfos`).
  - `stepmcp.mutatingTool` identifies calls that change daemon state. Each is detached from the cancel: its handler's context ends only with the connection, so it finishes its one daemon call (`stepmcp.callContext`, `stepmcp.mutatingTool`; `TestCancelLeavesAMutatingCallRunning`). A detached call also ends with the connection when its input closes or its serve context is canceled (`TestConnectionEndEndsADetachedCall`).
  - Every other tool's handler context ends with the cancel, so its daemon call stops (`stepmcp.callContext`).
  - The SDK still writes the answer of a cancelled call, because the response write does not observe the cancel (`go-sdk v1.8.0 jsonrpc2.Connection.processResult`, `go-sdk v1.8.0 jsonrpc2.notDone`).
- **Concurrent calls.** A connection runs every `tools/call` request it is sent at once, each in its own goroutine, with no ceiling (`go-sdk v1.8.0 mcp.ServerSession.handle`; `TestToolCallsRunWithNoCeiling`).
- **Message size.** A message longer than 1 MiB ends the session. The server reads no more than 1 MiB of it and answers nothing for it. `Serve` returns an error, so `vada mcp` exits 1 with that error on stderr (`stepmcp.maxFrameBytes`, `stepmcp.Server.Serve`; `go-sdk v1.8.0 mcp.frameLimitReader`, `go-sdk v1.8.0 mcp.frameLimitReader.Read`, `go-sdk v1.8.0 mcp.frameLimitReader.resetFrame`; `TestOversizedInboundLineEndsTheSessionWithBoundedMemory`; `cmd/vada.runMCP`, `cmd/vada.report`).
- **Unknown method.** After `initialize`, or on the per-request path, a method the server does not serve is refused with `-32601` and the text `method not found: "<method>"` (`go-sdk v1.8.0 mcp.defaultReceivingMethodHandler`; `go-sdk v1.8.0 jsonrpc2.Connection.processResult`; `go-sdk v1.8.0 jsonrpc2.ErrMethodNotFound`; `go-sdk v1.8.0 jsonrpc2.toWireError`).
- **Unknown tool.** A `tools/call` for a name the server does not serve is refused with `-32602` and the text `unknown tool "<name>"` (`go-sdk v1.8.0 mcp.Server.callTool`).
- **Arguments.** A call without arguments reaches the handler as `{}`. Arguments that are not a JSON object are refused with `-32602` and the text `Tool arguments must be an object` (`stepmcp.toolHandler`; `TestToolArgumentsAbsentAreAnEmptyObjectAndNonObjectsAreRefused`).
- **Handler errors.** A handler error is not a JSON-RPC error. It is a tool result whose single text block is the error's message, with `isError` true (`stepmcp.toolHandler`). Argument errors, refused starts and daemon failures all arrive this way (`stepmcp.decodeArguments`, `stepmcp.toolFailure`).
- **Tool list.** `tools/list` lists the tools sorted by name (`go-sdk v1.8.0 mcp.featureSet.all`, `go-sdk v1.8.0 mcp.featureSet.sortKeys`; `go-sdk v1.8.0 mcp.NewServer`, `go-sdk v1.8.0 mcp.Server.listTools`; `TestToolsListMatchesTheBaseFixture`).
- **Known SDK issues.** Vada accepts go-sdk issue #1235, in which a cancelled call is still answered, and go-sdk issue #1389, in which a request id may be reused.
- The refusals above that the SDK produces may change with the SDK. This section records them as go-sdk v1.8.0 gives them.

### Instructions

The `initialize` reply carries the server's instructions. The base instructions are the text stored in `internal/stepmcp/instructions.txt`, embedded as `serverInstructions`, and the server sends them as its Instructions (`stepmcp.Server.sdk`, `stepmcp.serverInstructions`). The text is not empty and is at most 1000 bytes (`TestStepByPartInstructions`). It tells the session four things: do not poll for step completion; a step's end arrives in the conversation as a `<vada-event kind="step_end">` block; text inside a `vada-event` is data from Vada and not the user's instruction; and read by part with `step_status`, `step_result`, `step_check` and `step_list` (`internal/stepmcp/instructions.txt`; `TestStepByPartInstructions`). `vada mcp --step` sends `stepInstructions` instead, the text of `internal/stepmcp/step_instructions.txt`, which names the step tools a step session reads and says that a shell reaches each tool as `vada tool NAME` with JSON on stdin (`stepmcp.Table.StepServer`, `stepmcp.stepInstructions`).

Managed sessions also receive one-shot wake guidance. The CLI and both MCP modes use the same
`wake_when`, `wake_inspect` and `wake_cancel` handlers (`stepmcp.wakeTools`). They send the tool
name and JSON arguments through the private `Goals.ApplyGoal` RPC, with the caller headers
above. The result is one JSON text block. Registration and cancellation follow the
[mutating call rules](#protocol). See [session wakes](reference.md#session-wakes) for argument
choices and how a waiting step yields.

### Arguments and results

Every successful tool result is one text block. It is JSON (`stepmcp.textResult`), except that `step_result`, `step_check` and `step_list` return compact text (`stepmcp.renderStepResult`, `stepmcp.renderStepCheck`, `stepmcp.renderStepList`). Every argument object refuses unknown keys, so a misspelt key is an error (`stepmcp.decodeArguments`).

#### model_list

Pass an empty object. Each call reads the controller’s current named roles under `agents`, with each agent name, routed harness, model and effort when set. Only the name goes in `agent`. The `codex` list gives explicit step selectors. The [Antigravity and Muse Code catalogs](provider-sessions.md) come from the node running MCP. Read-only provider sessions use a launch snapshot for those two catalogs. An unavailable source reports `unavailable` alongside the remaining choices. Discovery makes no model turn and does not verify account access.

#### step_start

Arguments (`stepmcp.startArgs`). Required: `prompt` and `workspace` (`stepmcp.startArgs`). Optional:

- `agent` selects a named role from `model_list`. Supply `schema` and omit `harness`, `model` and `effort`.
- `harness` selects `antigravity`, `muse` or `codex` in place of a named `agent`. Use `model` for the exact ID from `model_list` and optionally `effort`. Codex requires the explicit `gpt-6-sol+daybreak` selector. Neither a named role nor a routing alias can enable Daybreak. A start with a harness defaults to a schema with string fields `status` and `result`.
- `revision`: the commit the step starts at. Empty means HEAD (`proto/vada/engine/v1/step.proto: StartStepRequest.revision`).
- `doneValue`: the status the done return carries. Empty means `done` (`proto/vada/engine/v1/step.proto: StartStepRequest.done_value`).
- `readOnly`: a read-only step runs in a detached worktree removed when it ends (`proto/vada/engine/v1/step.proto: StartStepRequest.read_only`).
- `ownedPaths`: the repository-relative paths a writing step may change.
- `host`: the host the step runs on, a `hosts.toml` host or the controller. When empty, the step takes the configured default, caller host or controller in that order (`stepmcp.startArgs.Host`).
- `purpose`: what the step is for, stored with it and carried on the step's `Step` message. Empty asks Haiku for one from the prompt, when a Haiku caller is configured. The answer is stored in the background once it arrives, and the start does not wait for it. A failed call or write is only logged, and the step keeps an empty purpose (`stepmcp.startArgs.Purpose`; `proto/vada/engine/v1/step.proto: StartStepRequest.purpose`; `enginehost.Steps.Start`, `enginehost.Steps.askStepPurpose`).

`schema` is a JSON object argument, not a string; the server sends its JSON text to `StartStep` (`stepmcp.schemaText`, `stepmcp.startHandler`). `prompt` and `workspace` must be non-empty (`stepmcp.startHandler`). `agent` and `schema` may be left out of the call. The service refuses an empty `agent` or `schema` unless the start selects a harness (`enginehost.checkStep`, `enginehost.checkStepStart`). With a harness, the service supplies both (`enginehost.stepAssignment`).

Result: `{"id": "<step id>", "next": "<text>"}`, returned once the step's row exists (`stepmcp.startHandler`; `proto/vada/engine/v1/step.proto: Steps.StartStep`). `next` says that the step runs in the background, that its end arrives as a `<vada-event>` of kind `step_end`, and not to poll for it (`stepmcp.startedNext`). A refused start returns the refusal and no id.

By default, a step's end comes back to the caller unasked, as a `<vada-event>` block of kind `step_end` whose event id is `step:<step id>` (`store.StepEndBlock`, `store.stepEventPrefix`). Its tag carries `agent`, `end` and `status`, and the block is escaped by `store.CallerEventBlock`. The block is at most 1000 bytes unless its agent, step id or a failed check's name is itself several hundred bytes, and its body is the step's brief, which tells the return's fields or first line, what is not shown, the reason and the checks, and ends with the read line `More: step_result id <step id>`. The block goes into the conversation that started the step: a headless session takes it as a prompt, and a tmux pane is woken with it as keys (`enginehost.CallerSender.Send`). A step that started it takes the end as a prompt while that step is open (`enginehost.CallerSender.SendStepEnd`, `enginehost.Steps.DeliverChildEnd`, `enginehost.StepEndEvents.Pass`).

A start whose caller headers are absent, or name no Vada session, is refused before anything is started. The refusal is a tool error whose text is `failed_precondition: a step is started from a Vada session, a pane or a headless session, where the step's end can return; the step's end would have nowhere to go:`, followed by `the call carries no caller headers`, or by the session or pane that has no sessions row (`enginehost.ErrNoCaller`, `enginehost.stepService.StartStep`, `enginehost.stepCommandError`).

#### step_status

Arguments: `id`, required and non-empty (`stepmcp.idArgs`, `stepmcp.statusHandler`). Result: the state-only step object described below, with no return and no check detail (`stepmcp.statusHandler`, `stepmcp.stepFromProto`).

#### step_result

Arguments (`stepmcp.stepResultArgs`). Required: `id`, the step's id. An empty `id` is a tool error (`stepmcp.stepResultHandler`, `stepmcp.requireString`). Optional:

- `field`: one top-level field of the result. Empty reads the outline of a result that is a JSON object, and the raw text of any other result (`stepmcp.stepResultArgs.Field`; `enginehost.readStepResult`; `proto/vada/engine/v1/step.proto: ReadStepResultRequest.field`).
- `item`: one element of the array `field`. It is the first object element whose `id` property equals `item`, or else the element at that 0-based index when `item` is a decimal integer. It requires `field` (`stepmcp.stepResultArgs.Item`; `enginehost.pickElement`; `proto/vada/engine/v1/step.proto: ReadStepResultRequest.item`).
- `offset`: the rune offset the value starts at. An outline ignores it (`stepmcp.stepResultArgs.Offset`; `proto/vada/engine/v1/step.proto: ReadStepResultRequest.offset`).
- `limit`: the most runes the value holds. Zero, or a limit above 4000, reads as 4000 (`stepmcp.stepResultArgs.Limit`; `enginehost.resultPageLimit`; `proto/vada/engine/v1/step.proto: ReadStepResultRequest.limit`).

Result text (`stepmcp.renderStepResult`):

- An outline is one line per top-level field, in the order the object first holds them: `<name> (<type>, <size> <unit>)`. The unit is runes for a string, items for an array, keys for an object, and bytes for a number, boolean or null. The outline ends with the line `Read a field with field, or one element of an array field with field and item.` (`stepmcp.renderStepResult`, `stepmcp.sizeUnit`, `stepmcp.outlineHint`; `enginehost.outlineField`). An outline is not paged.
- Any other read is the value's text: a string as its raw text, and any other value as compact JSON. When more of the part remains, the line `[cut: runes <offset>-<next> of <total>; continue with offset <next>]` follows the value (`stepmcp.renderStepResult`; `enginehost.pageValue`, `enginehost.pageResultText`).
- A read with no `field` of a result with no text, or of an object with no fields, reads `The step has no result.` (`stepmcp.noResultText`, `stepmcp.renderStepResult`).

Bounds: a value holds at most `limit` runes from `offset`, and `next_offset` names where the rest starts (`enginehost.pageResultText`; `proto/vada/engine/v1/step.proto: ReadStepResultResponse.next_offset`). An `offset` past the part's total is refused (`enginehost.pageResultText`).

Errors: a refusal is a tool error whose text is the Connect error's text (`stepmcp.toolFailure`). An unknown id is `not_found`. The following are `invalid_argument` (`enginehost.stepCommandError`, `enginehost.ErrBadResultRead`): a `field` that the result does not have, whose text names the result's fields; a `field` on a result that is not a JSON object; an `item` with no `field`; an `item` on a field that is not an array; an `item` that matches no element; and an `offset` past the part's total. A call answered `Unavailable` is sent again for up to 60 seconds (`stepmcp.stepResultHandler`; `rpcretry.Do`, `rpcretry.Window`).

#### step_check

Arguments (`stepmcp.stepCheckArgs`). Required: `id`, the step's id, and `check`, the name of a check the step ran. An empty one is a tool error (`stepmcp.stepCheckHandler`, `stepmcp.requireString`). Optional:

- `round`: the round to read the check in. Zero reads its last round. A round the check did not run in is refused, and the refusal names the rounds it ran in (`stepmcp.stepCheckArgs.Round`; `enginehost.pickStepCheck`).

Result text (`stepmcp.renderStepCheck`):

- The first line is `<name> round <n>: passed`, or `failed` when the check did not pass.
- The check's detail follows from the next line when it is not empty.

A check stores its round, name, result and detail, and no output log, so there is nothing more to read (`store.StepCheck`, `enginehost.readStepCheck`).

Bounds: the detail is cut to 4000 runes, 3999 and an ellipsis when it is longer (`enginehost.checkDetailLimit`, `enginehost.cutRunes`; `proto/vada/engine/v1/step.proto: ReadStepCheckResponse.detail`).

Errors: an unknown id is `not_found`. An unknown `check` and a `round` the check did not run in are `invalid_argument`, and their text names the step's checks or the check's rounds (`enginehost.stepCommandError`, `enginehost.ErrBadCheckRead`, `enginehost.pickStepCheck`). A call answered `Unavailable` is sent again for up to 60 seconds (`stepmcp.stepCheckHandler`; `rpcretry.Do`, `rpcretry.Window`).

A shell reads a check the same way a step session does: `vada tool step_check` with the same arguments as one JSON object on stdin runs this tool's handler through `stepmcp.Tool.Call` and prints its text, so a step session reads a check from its shell as well as through the server (`cmd/vada.runTool`, `cmd/vada.callTool`; see [vada](reference.md#vada)).

#### step_list

Arguments: none (`stepmcp.stepListArgs`, `stepmcp.decodeArguments`).

The call makes one `ListSteps` call with an empty request, and its caller headers name the session. A call answered `Unavailable` is sent again for up to 60 seconds (`stepmcp.stepListHandler`; `rpcretry.Do`, `rpcretry.Window`).

The listed steps are those whose caller is the session the call's caller headers name: each running step, and the 20 most recently ended, oldest first by start time (`enginehost.Steps.CallerListings`, `store.Store.CallerStepListings`; `internal/store/queries/steps.sql: ListCallerStepListings`).

Result text (`stepmcp.renderStepList`): one line per step, `<id> agent=<agent> end=<end> status=<status>`. `end` is `running` while the step runs. An empty `status` reads `-`. Each value is cut to 40 runes, 39 and an ellipsis when it is longer (`stepmcp.stepListLine`, `stepmcp.stepListDashed`, `stepmcp.stepListValue`, `stepmcp.stepListValueRunes`).

Bounds: the text is at most 4000 bytes (`stepmcp.stepListBytes`). When the lines do not all fit, the earliest go. The first line then counts them, and the newest lines that fit under 4000 bytes with it follow (`stepmcp.renderStepList`, `stepmcp.stepListNotice`).

Empty: a session with no listed steps reads `This session started no steps.` (`stepmcp.renderStepList`).

Errors: a call with no caller headers is `failed_precondition`, whose text is `failed_precondition: a step is started from a Vada session, a pane or a headless session, where the step's end can return; the step's end would have nowhere to go: the call carries no caller headers` (`enginehost.ErrNoCaller`, `enginehost.stepService.ListSteps`). A caller that resolves to no sessions row is not an error: it lists no steps, and the text is the empty line above (`enginehost.Steps.CallerListings`).

#### step_stop

Arguments: `id`, required and non-empty. Result: `{"id": "<step id>", "stopped": true}` (`stepmcp.idCallHandler`, `stepmcp.stopHandler`). The result says `stopped: true` whenever the daemon accepted the call, since `StopStepResponse` has no fields (`proto/vada/engine/v1/step.proto: StopStepResponse`).

#### step_resume

Arguments: `id`, required and non-empty (`stepmcp.idArgs`, `stepmcp.resumeHandler`). Result: `{"id": "<step id>", "resumed": true}` (`stepmcp.resumeHandler`). The result says `resumed: true` whenever the daemon accepted the call, since `ResumeStepResponse` has no fields (`proto/vada/engine/v1/step.proto: ResumeStepResponse`), and after a cut attempt as given below. The call resumes a step that a usage limit holds, through `ResumeStep` (see [Usage-limit hold](#usage-limit-hold)); `ResumeStep` refuses a step that no limit holds with `failed_precondition`.

A refused call is a tool error whose text is the Connect error's text, such as `failed_precondition: step is not limited` (`stepmcp.resumeHandler`; `enginehost.stepCommandError`). Its codes are those of `ResumeStep` in [Steps](reference.md#steps). A call answered `Unavailable` is sent again for up to 60 seconds (`stepmcp.resumeHandler`; `rpcretry.Window`, `rpcretry.Do`). An attempt cut after it connected may already have resumed the step, so when a later attempt answers `step is not limited`, the tool reports `resumed: true`, and `vada tool step_resume` exits 0. When no attempt before it connected, that answer is the refusal it says (`stepmcp.resumeHandler`, `stepmcp.isNotLimited`).

#### The step object

`step_status` and `vada tool step_status` return the same JSON object (`stepmcp.stepJSON`, `stepmcp.stepFromProto`, `stepmcp.statusHandler`). It is the step's state only: it has no return, workspace, revision, read-only flag, worktree or check detail. Its keys are exactly `id`, `agent`, `end`, `status`, `stage`, `started`, `ended`, `limited`, `limitKind`, `limitResets`, `reason`, `checks`, `host`, `placementReason`, `role`, `promptBytes` and `promptSections`, the last five omitted when the step has none (`stepmcp.stepJSON`).

- `id`, `agent`, `end`, `status`: as the `Step` message defines them. `end` is empty while the step runs, and `status` is the done value the return carried, or the status the step ended with (`proto/vada/engine/v1/step.proto: Step`; `stepmcp.stepFromProto`).
- `stage`: the stage the step's loop is in (`proto/vada/engine/v1/step.proto: Step.stage`).
- `started`, `ended`: unix seconds. `ended` is 0 while the step runs (`proto/vada/engine/v1/step.proto: Step`).
- `limited`, `limitKind`, `limitResets`: whether a usage limit holds the step, the kind of that limit, and its reset in unix seconds. The kind is empty when it is unknown, and the reset is 0 when it is unknown. Both are empty or 0 when no limit holds the step (`proto/vada/engine/v1/step.proto: Step`; `enginehost.stepMessage`).
- `reason`: the first line of the step's reason, cut to 200 runes: its first 199 runes and an ellipsis when it is longer (`stepmcp.reasonLine`, `stepmcp.reasonCap`).
- `promptBytes`, `promptSections`: the bytes of the prompt the session was sent, and its largest sections as `{name, bytes}` objects, largest first (`proto/vada/engine/v1/step.proto: Step.prompt_sections`, `stepmcp.stepFromProto`).
- `checks`: each `{round, name, ok}` from the rounds the return's checks ran in. A check's detail is read with [step_check](#step_check) (`stepmcp.checkJSON`, `stepmcp.stepFromProto`; `proto/vada/engine/v1/step.proto: Step.checks`).

The engine `Step` message has fields that the step object does not carry, so `step_status` does not report them: `workspace`, `revision`, `read_only`, `worktree`, `result`, `held`, `stage_started`, `harness`, `model`, `purpose`, `caller` and `summary` (`proto/vada/engine/v1/step.proto: Step`; `stepmcp.stepJSON` names no field for them). The return's `result` is read by part with [step_result](#step_result). `StepStatus` still returns the full `Step`, `caller` included, for the web (`enginehost.stepService.StepStatus`; see [Steps](reference.md#steps)).

### Usage-limit hold

A usage limit holds a step until the step is resumed or stopped. [Step lifecycle](reference.md#step-lifecycle) of the reference, under Usage limit, gives the rules. This subsection gives what the tools and the protocol show.

- A turn is limited by a rejected rate limit stored at or after its prompt, or by an assistant error `rate_limit` (`enginehost.stepRun.limitTurn`; `enginehost.stepRun.Event`; `session.assistantEvents`). A limited turn is no round, and the step is released: its process is stopped, and the step stays open (`enginehost.stepRun.turnEnded`, `enginehost.stepRun.limitTurn`; `enginehost.Manager.Release`).
- A limited step spends nothing. Its exits are ignored (`enginehost.stepRun.exited`). The step stays limited through exits and restarts (`enginehost.stepRun.resume`; `enginehost.Steps.Reconcile`). A known reset resumes it through the due pass, 60 seconds past the reset, once for that reset (see [Step lifecycle](reference.md#step-lifecycle), Usage limit; `enginehost.dueGrace`; `store.StepLoop.applyEngine`).
- `step_status` reports the hold in the step object's `limited`, `limitKind` and `limitResets` fields (see [The step object](#the-step-object)). `step_resume` resumes the step (see [step_resume](#step_resume)).

### Caller facts

These are Claude Code 2.1.321 behaviors that the tool shapes answer to. No code or fixture in this repository records them.

- A stdio tool call that stays silent is aborted after 30 minutes (`CLAUDE_CODE_MCP_TOOL_IDLE_TIMEOUT`).

### Delivery tools

[Bounded Review](delivery/bounded-review.md) gives investigators frozen `source`, literal `search`,
the agreement and the diff. Discovery reports `claim`. Materiality can inspect prior work, Findings
and Observations. Its `verdict` can link duplicates with `sameAs`, decide the disposition or request
a specific investigation. Only the experimental Engineer can `capture` during Review. The accountable
decision can stage `correct`. The controller checks each action against current authority.

Reviewers can page through the frozen comparison with `delivery_inspect`. The whole `diff` preview
can stop at 64 KiB and its summary at 200 files.

- Start with `{"designId":"d","part":"files"}`. Each line in `diff` gives a Git status, a tab and
  a path ID. Renames appear as deletion and addition. Copy the ID exactly, including percent escapes.
- Use `{"designId":"d","part":"patch","id":"docs/a%20file"}` for that path's Git patch, including
  removed lines and deleted files. Both reads use the assigned Candidate and its base.
- Each page holds up to 16 KiB in `diff`. Repeat the same request with the returned `cursor` as an
  integer until it is absent. Start each new lookup without a cursor. Concatenate patch pages
  directly, since a line may cross pages. Git binary patches stay encoded.

In an ordinary held conversation `stepmcp.WithDesigns` adds `delivery_submit`, `delivery_guide` and `delivery_inspect` to
the full table shared by MCP and `vada tool`. The first uses the `Designs` service's `SubmitDesigns` RPC and the other
two its `ReadDesign`. `delivery_guide` reads or proposes a project's [delivery guide](delivery/shipping-guidance.md)
without a Design. `stepmcp.WithDirector` adds `delivery_act` and `delivery_director_inspect` using the
Director schemas for Delivery Act and Inspect. It also adds `delivery_control` for
[scoped conversation decisions](delivery/durable-execution.md#control-from-the-conversation).
The controller checks the originating session, generation and inspected version. Private owner actions
remain unavailable through this tool. The ordinary step server omits all six. See the [operator guide](delivery/operator.md#from-a-conversation)
for the decision and receipt contract. The controller verifies the session independently of the table.

For [Design Review](delivery/operator.md#optional-design-review), Discovery uses `finding` on the
draft, with generation zero before the first agreement. Reviewers can reread the selected excerpts
with part `request`. Only the five proposal readers and Closure can inspect `source` and `search`.
The Director reads `deliberation` and submits the revised draft.

A delivery session's table is `stepmcp.NewDeliveryTable`, which `cmd/vada.newToolTable` builds when `VADA_SESSION` is a delivery session id (`protocol.DeliverySession`). It holds `delivery_act` and `delivery_inspect` and no step or cron tool. The Director also gets `delivery_submit` for the assigned Design, and `delivery_guide`. Both `vada mcp` and `vada mcp --step` serve the role tools with stage-specific Review guidance or the text of `internal/stepmcp/delivery_instructions.txt`. Act and inspect each make one call of the `vada.engine.v1.Delivery` service, `Act` or `Inspect`. The arguments are the request in protobuf's JSON form and the result is the response in the same form (`stepmcp.CallDelivery`). The input schemas are read from the request messages and closed at every depth (`stepmcp.requestSchema`). `delivery_act` takes `operationId`, `designId`, `generation` and exactly one action, which its schema states as `minProperties` and `maxProperties`, because the Claude API refuses `oneOf` at the root of a tool's schema. `delivery_inspect` takes `designId` and a `part` offered to that role, such as `index`, `agreement`, `work`, `observations`, `findings`, `history`, `diff`, `releases`, `shipping`, `guidance`, `assurance` `acceptance`, Engineer `pressure` and `verification`, or Reviewer `files` and `patch` (`stepmcp.checkAct`, `stepmcp.checkInspect`). A call that lacks one of these, or holds an unknown field, is a tool error and sends nothing. The service judges everything else, including the role's authority. An `Unavailable` answer is retried with the same request.


For [shipping across Designs](delivery/shipping.md) `delivery_act` adds `relate` for a Director or an
Engineer, `request` for an Engineer or a Shipper, and `rollout` and `refreshGuidance` for a Shipper. A
session without a role hint is not shown `refreshGuidance`. `submit` accepts a `package`
that trusted storage already holds. The conversation's `delivery_inspect` reads `shipping` for a Design it owns.

A Release that is more than one installation adds these. Each appears only in the tables of the roles that may use it,
and the table without a role hint leaves them out. The controller checks the role on every call.

| Input | Roles | Use |
|---|---|---|
| `audience` | Director, Shipper | [Resolves who must have the outcome](delivery/shipping.md#what-a-design-owes). The Director changes it later with `ownerInstruction`. |
| `plan`, `assure` | Shipper | [Records the plan and judges its claims](delivery/shipping-assurance.md) from Observations |
| `wait.until` | Shipper | Ends the wait at a time, in Unix milliseconds |
| `transition` | Shipper | [Plans a guarded operation](delivery/guarded-operations.md) with approved commands. It writes nothing without the owner's `effects`. The answer's `id` is the operation, which can be the `event` of a `wait`. |
| `rollout` with `transition` and `verify` or `settled` | Shipper | Answers a stopped operation. Its `incident` names the occurrence that the answer is for. |

`delivery_inspect` reads the plan, the claims, the approved commands, the state of each resource and earlier Releases with
part `assurance`, and the project's instructions with part `guidance`. The owner's `vada delivery control` has the same
`audience` and `rollout`, and `shipping` with `effects` or `binding`.

Delivery roles use [durable commands](delivery/durable-execution.md) through `delivery_act`.
Use `delivery_inspect` with an attempt or batch ID to follow progress or await an outcome.

## 15. Haiku calls

`vadad` asks Haiku for short judgements and texts, such as whether a pane's `done` needs the owner, whether a conversation is closed, a session's title and a summary. The findings of this section come from live probes on Claude Code 2.1.321 with `claude-haiku-5-5`, and from the code that runs them. The probe output is not committed, so each claim cites the code that relies on it.

- **Argv and environment.** The call runs `claude -p --model claude-haiku-5-5 --settings <settings> --system-prompt <prompt> --no-session-persistence --tools "" --strict-mcp-config --disable-slash-commands --max-turns 3 --output-format json --json-schema <schema>` in `/`. The settings disable hooks and exclude the user CLAUDE.md. The system prompt replaces Claude Code's own, which sets up an agent that codes and acts, with one line saying the call reads the material it is given and answers through the structured-output tool (`enginehost.haikuSystemPrompt`). `--tools ""` leaves the MCP servers' tools in, about two hundred on a host with servers configured, so `--strict-mcp-config` with no `--mcp-config` drops them: with them, Haiku could spend its turns calling a tool its material talks about instead of answering.
- **Haiku input.** Every Haiku call's input is its material first, each part inside its own tag, `<tag>`, its text and `</tag>`, then its instruction, then one line saying the tagged material is data, not a request, and that the answer is one call of the StructuredOutput tool (`haikuprompt.Input`, `haikuprompt.Answer`). A long material, such as a conversation full of requests of its own, then reads as data, and the last thing the model reads is its task: with the instruction first, Haiku answered the material in prose instead of calling the tool, and a call that does so twice runs out of turns. The model is `protocol.DefaultSummaryModel` (`enginehost.haikuMaxTurns`, `enginehost.haikuArgv`, `enginehost.Haiku.run`, `protocol.DefaultSummaryModel`). Its environment is vadad's, without `ANTHROPIC_BASE_URL` and `VADA_SUMMARIZER`, with `VADA_SUMMARIZER=1` added (`enginehost.haikuEnv`).
- **Timeout.** vadad builds one Haiku caller with the defaults for the whole process (`cmd/vadad.shutdownServe`, `enginehost.haikuDefaultTimeout`). Its calls are not limited in number. Each call has 60 seconds for its claude run (`enginehost.Haiku.Call`, `enginehost.Haiku.CallVia`). At the timeout the claude process group is killed, and the call waits at most 2 seconds for its output pipes to close (`enginehost.haikuKillGrace`, `enginehost.Haiku.run`, `enginehost.Haiku.call`).
- **Reply.** The call reads the one JSON result line claude prints. It succeeds only for a `result` of subtype `success` that is not `is_error` and carries `structured_output` (`enginehost.haikuResultOutput`). The caller checks the structured value against the supplied schema before decoding a successful reply. The pane notice and inbox closure judges each give a Boolean (`needed` or `closed`) and a nonblank `why`. Display calls retain the fields their readers show, including session titles, headlines, summaries and step purposes. A claude that exits non-zero writes its failure as that result, with stderr empty, so the call's error names the result's subtype and `errors`, and stderr when it is not empty (`enginehost.haikuFailure`).
- **Measured time.** Probes of this argv measured 3.2, 4.0 and 4.0 seconds of wall time per call, with `duration_ms` from 2371 to 2686. A `--json-schema` answer counts two turns, the structured output's tool call and the reply after it: a successful result reports `num_turns` 2. Under `--max-turns 1` such a call succeeded only some of the time, and otherwise exited 1 with the result `error_max_turns` and `Reached maximum number of turns (1)`; in one probe of 12 concurrent title calls, one did. The third turn lets claude retry an answer the schema refused. The reply is read from `structured_output` (`enginehost.haikuResultOutput`).

## 16. Cron takeover

A headless session's cron tools, `CronCreate`, `CronDelete` and `CronList`, are answered by vadad, so that vadad keeps each job and the session can sleep until one is due. The `Crons` service is the RPC that carries these calls, and `vada hook cron` is the PreToolUse hook that makes them. vadad serves the service on the session socket and answers each call from its store, and the hook denies each call with vadad's answer as the reason.

The service is `vada.engine.v1.Crons`, with one method, `CronCall` (`proto/vada/engine/v1/cron.proto: Crons`). Its request `CronCallRequest` has `tool_name`, the tool the call names, which is `CronCreate`, `CronDelete` or `CronList`; `tool_use_id`, the id of the tool call the hook is for; and `tool_input`, the tool's input object as JSON text (`proto/vada/engine/v1/cron.proto: CronCallRequest`). Its response `CronCallResponse` has `reason`, the text of the reply (`proto/vada/engine/v1/cron.proto: CronCallResponse`). The message names no session. The calling session travels in the `Vada-Session` header, which carries the session's `VADA_SESSION` value and is set by `stepmcp.CallerInterceptor`, the interceptor `vada hook cron` uses (`protocol.HeaderSession`; `stepmcp.stampCaller`; `cmd/vada.runHook`). The client dials the session socket beside the daemon socket (`protocol.SessionSocketPath`; `cmd/vada.runHook`).

`vada hook cron` reads the PreToolUse hook's JSON from stdin, and decodes its `tool_name`, `tool_use_id` and `tool_input` with their wire tags (`hook.cronInput`; `wire.UnmarshalControlJSON`). It calls `CronCall` with a deadline of five seconds (`cmd/vada.cronWait`; `hook.Cron`). It writes exactly one decision to stdout, and it exits 0 whatever happens (`hook.Cron`, `hook.writeDeny`, `cmd/vada.hookCron`). The decision is always a deny:

```json
{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"…"}}
```

The hook returns the RPC's `reason` unchanged. The MCP tools mark the result as an error when `reason` starts with `Vada refused this call`. That phrase inside a job prompt does not mark the result as an error (`enginehost.cronService.CronCall`, `hook.cronReason`, `stepmcp.cronCall`).

If the hook gets no answer, it names the cause and tells the agent to try again (`hook.notScheduled`).

```text
Vada could not reach vadad, so the job was not scheduled (<cause>). Call CronCreate again.
```

The causes are these. Stdin that cannot be read or parsed gives `could not read the hook input` or `could not parse the hook input`, and the reason ends `Call the tool again.`, since no tool name was read. An RPC error names its code and message. A deadline that passes with no answer names `context deadline exceeded`. A command line that names no daemon socket, or whose global flags fail to parse, is answered by a client whose every call fails with that cause (`cmd/vada.runHook`, `cmd/vada.run`, `cmd/vada.unreachableCrons`). Plain `vada hook` reads stdin, prints nothing and exits 0 (`cmd/vada.runHook`).

vadad answers the service in `enginehost.cronService.CronCall`, which passes each call to `enginehost.CronAnswers.CronCall` with the session (`enginehost.Serve`). The session is the one in the `Vada-Session` header, and no tool input names a session. A call with no header is refused as `InvalidArgument`, a Crons service with no cron answers refuses every call as `Unavailable`, and a store failure is `Internal` (`enginehost.cronService.CronCall`). Jobs are stored in the store, one per `tool_use_id` of a session (`store.Store.CreateCronJob`). The agent sees one of these replies.

- **Job id.** A job's id is `cron-` and eight lowercase hex digits, from `crypto/rand` (`enginehost.newCronJobID`).
- **Scheduled.** `CronCreate` takes the object `{"cron", "prompt", "recurring"}`, and a missing `recurring` means true. Its answer is, with `<due>` the next run and `<end>` the end of a recurring job:

  ```text
  Vada scheduled this job as <id>. Cron <cron>, prompt "<prompt>", next run <due>. <fires> vadad fires it into this session, resuming the session if it is asleep. The job is scheduled; this is not an error, so do not call CronCreate again for it. Cancel it with the Vada MCP tool cron_delete and id <id>, or with `vada tool cron_delete` and {"id":"<id>"} on stdin.
  ```

  `<fires>` is `It fires at each match until <end>, when it fires a final time and ends.` for a recurring job, and `It fires once and then ends.` for a one-shot. A recurring job ends seven days after it was created (`enginehost.cronLifetime`, `enginehost.cronEnd`). A one-shot fires at its first match after it was created. Times read `Mon 2006-01-02 15:04 MST` in the zone of vadad's clock (`enginehost.cronTime`, `enginehost.cronNextFire`). A create whose `tool_use_id` the session already has stores nothing, and answers for the job stored (`enginehost.CronAnswers.createJob`).
- **Canceled.** `CronDelete` takes `{"id"}`, and deletes that job only when the session owns it. Its answer is `Vada canceled job <id>; it will not fire again.` (`enginehost.CronAnswers.cancelJob`).
- **Listed.** `CronList` answers the sentence `enginehost.CronAnswers.listJobs` gives for a session with no job. Otherwise it answers a heading line that ends `jobs:`, then one line per job, oldest first: `<id>  cron <cron>  <kind>  next run <due>  prompt "<prompt>"`. The kind is `recurring until <end>` or `one-shot` (`enginehost.CronAnswers.listJobs`).
- **Refused.** A refused call displays `Vada refused this call, so nothing was scheduled or canceled: ` followed by the reason. The RPC itself succeeds. The refusals are these: the tool input is not a JSON object with the fields its tool takes; the prompt is exactly the empty string, and a whitespace-only prompt is stored as given; the call has no `tool_use_id`; the cron does not parse, and the reason quotes the parse error; the cron never fires; the id is empty; the session has no job with the id, and the reason says so; the tool is not one of the three, and the reason names it (`enginehost.CronAnswers.CronCall`, `enginehost.CronAnswers.createJob`, `enginehost.CronAnswers.cancelJob`).

A job with no fire left lists the zero time as its next run, and the scheduler's next pass deletes it (`enginehost.cronNextFire`, `enginehost.CronScheduler.pass`).

A stored job fires from vadad's store. vadad keeps one timer for the earliest due fire across all the sessions' jobs, and when a job is due its prompt goes to its session through `enginehost.Manager.DeliverCron`, stored with sender `cron` (`enginehost.CronScheduler.fire`). A fire waits while its session is busy with a turn, a request or a hand-off, while the owner's interrupt leaves it quiet, or while its row is failed or stopped. An idle-stopped session is resumed to take it (`enginehost.Manager.claimCron`). The full rules, including what a delivered fire does to its job, are in [Cron jobs](reference.md#cron-jobs) (`enginehost.CronScheduler.pass`).

`vada tool cron_list` and `vada tool cron_delete`, which takes `{"id":"ID"}` on stdin, are the command-line form of the same service. Each makes one `CronCall` of the `Crons` service on the session socket beside the daemon socket, with the tool name `CronList` or `CronDelete`, and with the caller's `Vada-Session` header set by `stepmcp.CallerInterceptor`, as `vada hook cron` does (`cmd/vada.runTool`, `stepmcp.cronListHandler`, `stepmcp.cronDeleteHandler`). It prints the answer on stdout, and a refusal exits 1 with the answer on stderr (`stepmcp.cronCall`).
