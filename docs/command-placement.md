# Command placement

Use `run_command` over MCP or `vada run` on the CLI. Both call `Commands.RunCommand` on the
session socket. The caller's session determines the workspace and authority. Upgrade the controller,
client and target node together.

## Choose where to run

| Work | MCP fields in addition to `operationId` and literal `argv` | CLI flags |
| --- | --- | --- |
| Quick command on the current host | None | None |
| Specific authorized host | `"host":"builder"` | `--host builder` |
| Project resource defaults | `"schedule":{}` | `--schedule` |
| Heavy or long work on an eligible host | `"schedule":{"cpus":4,"memoryMib":8192}` | `--cpus 4 --memory-mib 8192` |
| Scheduled work pinned to one host | Add `"host":"builder"` alongside `schedule` | Add `--host builder` |

Use the configured fleet name for a pin. An unknown target is refused. If the selected host is
unavailable, the request can stay pending. A pin does not authorize a substitute.

Each new operation runs **fresh by default**. For scheduled work only, set **top-level** `"reuse":true`
or pass `--reuse` if equivalent evidence will answer your question. Vada can join an eligible live
execution or return an eligible completed result. Otherwise it runs the command. Only the caller opts
in. No command name or allowlist implies reuse. Keep timing measurements, checks of changing external
state and commands with effects fresh. A new measurement needs a new operation ID.

Use positive CPU and memory amounts together. For the full schedule use MCP or send the same JSON
to `vada tool run_command` on stdin. For example, `quiet` reserves a host for an isolated measurement.
See [scheduling](delivery/fleet-scheduling.md) for resources, project rules and source selectors.

```sh
vada run -- git status --short
vada run --host builder -- git rev-parse HEAD
vada run --id unit-1 --async --cpus 4 --memory-mib 8192 --reuse -- go test ./internal/example
vada run --id unit-1
vada run --id unit-1 --await
vada run --id unit-1 --cancel
```

## Submit and recover

The CLI prints the operation ID to stderr on submission. Supply your own ID before a call that might
disconnect. A new command waits by default. Use `--async` to return after submission. JSON on stdout
names the operation and phase, with placement, bounded combined output, exit code and limitations when
available. An awaited nonzero exit also sets the CLI status. A negative exit means no exit was observed.
An uncertain outcome can have effects. Inspect them before choosing a fresh ID.

MCP submits asynchronously by default. Each line below is a separate `run_command` call.

```jsonl
{"operationId":"status-1","argv":["git","status","--short"],"await":true}
{"operationId":"unit-1","argv":["./check"],"schedule":{"cpus":4,"memoryMib":8192},"reuse":true}
{"operationId":"bench-1","host":"builder","argv":["./bench"],"schedule":{"cpus":4,"memoryMib":8192,"quiet":true}}
{"operationId":"unit-1"}
{"operationId":"unit-1","await":true}
{"operationId":"bench-1","cancel":true}
```

Read by operation ID alone. Add `await` to wait or `cancel` to request a stop. Retry a lost submission
unchanged under its original ID to recover the receipt, even for fresh work. Changing the command under
that ID is refused. Reuse across operations is a separate choice.

## Ordinary conversations

Operation IDs follow the verified conversation across moves. An owner outside Vada on the controller
has a separate namespace. Ordinary steps have no command tool. The source is the session's recorded
directory, optionally a relative MCP subdirectory, or the local owner CLI's current directory.

Asynchronous commands report completion to the conversation even without a Goal. Use
[`wake_when`](reference.md#session-wakes) with `commands` set to the operation IDs to group
results or wake on the first success. A synchronous submission needs no extra wake.

For unscheduled work on the same host the command runs there and can change it. Across hosts
Vada copies the Git checkout at staging, including history, index, unstaged edits and nonignored
untracked files. A nested working directory stays nested. Keep the source available through staging.
The destination copy is disposable. Its changes do not flow back. A cross-host command needs a Git
workspace. Avoid untracked credentials. Arguments are literal, stdin is closed and the worker uses
a reduced environment. Ordinary commands receive no Delivery bindings.

### Schedule from a new project

At the root of a committed Git checkout, supply CPU and memory to run with host tools.
Even a remote checkout can schedule directly without registration, a Design, a host list
or a controller checkout. For example, use `vada run --cpus 2 --memory-mib 2048 -- ./test`.

To set resource defaults or activate a specific environment, commit `.vada.toml` at the
Git root and open the conversation there.

```toml
[environment]
activate = "flake"
shell = "default"

[scheduling]
cpus = 4
memory_mib = 8192
```

Use `activate = "host"` without `shell` to run with host tools. A flake needs committed
`flake.nix` and `flake.lock`. List any extra activation files in `environment.inputs`.
Supply CPU and memory defaults together, or specify both on each request.

The owner's request to schedule this project authorizes setup. On first use the conversation
includes that latest verified message in full in `run_command`. For example, if the owner
says “Schedule the tests for this project.” the submission can be

```json
{"operationId":"tests-1","argv":["./test"],"schedule":{},"ownerInstruction":"Schedule the tests for this project."}
```

The equivalent CLI flag inside the conversation is
`--owner-instruction 'Schedule the tests for this project.'`. A message can establish a grant
for one checkout. If setup fails before the command is recorded, retry with the same message.
Subsequent commands can omit `ownerInstruction` or use `vada run --schedule -- ./test`.
The owner's own command on the controller also authorizes first use. A new configured checkout
or changed activation settings or inputs need a fresh request. Explicit resource amounts
override the defaults. An existing explicit Delivery environment takes precedence.

Existing `scheduling.hosts` entries in the file remain part of setup approval. Adding entries
still needs a fresh request. Changing resource defaults or removing entries needs none.
Compatible enrolled hosts can run public work even when absent from that list. To restrict
placement, use the [Scheduler conversation](delivery/fleet-scheduling.md#talk-to-the-scheduler).
A plain command still runs directly.

## Delivery

A commissioned Director, Engineer, Implementer or Shipper uses the same tool. The session identifies
the commission. For evidence from a conversation directing a Design, include **both** `designId` and
the agreed `generation`. Use `revision` for a current accepted Candidate, or `release` and `destination`
to exercise a confirmed publication. Keep the Design identifiers on follow-up calls from that
conversation. The placement generation in the session header is independent of the Design generation.

```json
{"operationId":"probe-1","designId":"example","generation":2,"revision":"accepted-1",
 "argv":["./probe"],"blueprints":["startup"],"await":true}
```

```sh
vada run --id probe-2 --design-id example --generation 2 --revision accepted-1 -- ./probe
```

Use the returned attempt and Observation as evidence. Engineers can compare against the agreed base
or set `revision` to a submitted Candidate ID for fresh verification. A delegated Shipper runs on the
accepted revision and uses `readback:true` for a separate fresh check before `delivery_act.confirm`.
Static reviewers cannot run commands. The experimental Engineer runs only synchronous, sequential
Candidate probes with `await:true`, without scheduling or reuse. Older `delivery_act.capture` requests
remain valid on the wire under the same authority checks.

Mandatory checks and project preparation retain their Design placement. Installed executable
verification stays on the confirmed publication machine. Inspect the attempt by ID through Delivery.
An owner can select a host on a retry batch. Joining an existing retry keeps its original placement.

In the owner's environment control, `commandHosts` lists additional direct destinations roles may select.
Scheduled public inputs can use compatible enrolled hosts subject to Scheduler restrictions.
[Conversation enrollment](delivery/fleet-scheduling.md#enroll-and-operate-machines) limits a machine or
type to the named project. A type shares one spending ceiling across its instances. Project scheduling
ceilings apply across linked worktrees and cannot raise an approved budget. Source-only enrollment
also excludes private bindings even when the project would otherwise permit them.
`bindingHosts` separately authorizes sending this profile's private files and values to specific
remote hosts. Both lists default to empty and must come from the owner. A tracked recipe cannot add
either grant. Placement alone cannot export private bindings. Keep the complete approved recipe when
rebinding and assess existing checks as described in [durable execution](delivery/durable-execution.md).

Clean checks and base comparisons run in separate linked worktrees with the selected commit's history.
Role preparation uses the Design's prepared path on the selected node, which must allow that directory.
Unscheduled workspace commands run in place on the role's host. A host override takes a disposable
snapshot and prepares dependencies there. Dirty runs identify HEAD and record their limits. Only the
worker activates tools, materializes approved files and runs dependency commands. Host tools, trust
and external resources must be available on the chosen machine.

## Recovery and privacy

The controller persists the request before launch. The authenticated fleet inbox carries typed work.
The node reserves a private spool, accepts staged input once and launches the existing leased worker.
The controller records staging before asking the worker to run. A lost staging reply can recover the
node's staged input. The permanent acceptance marker and lease prevent duplicate starts after reconnect.
A missing spool after handoff or a lost accepted worker yields uncertainty. Cancellation follows the
original host. A disconnected node may continue until it receives the stop. Deadlines on Delivery
attempts travel with the job. Reconnecting collects the terminal receipt without repeating the command.

Preserve controller and node state directories across upgrades, including `delivery/commands` and the
controller's `delivery/profiles`. Protect the private database, fleet inbox, agent records and backups
like the source checkout and bindings. They can contain job inputs while retained. Worker cleanup
removes disposable checkouts, scratch space and transferred profile data from the node request.
Successful preparation retains materials until role release. Inspect interrupted transfers and failed
role trees before manual cleanup. Treat authorized machines and processes as trusted. Output filtering
cannot prevent a process deliberately disclosing data. Keep secrets out of argv and evidence.
