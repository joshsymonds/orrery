# Command placement

Use the fleet name from the controller's hosts file. Upgrade both binaries and the target node before use.
An unknown target is refused. An unavailable host can leave a command pending. Orrery never substitutes
another host. No scheduler or additional Design is involved.

## Ordinary conversations

```sh
orrery run --host vermissian -- git status --short
orrery run --host vermissian --id unit-1 --async -- go test ./internal/example
orrery run --id unit-1
orrery run --id unit-1 --await
orrery run --id unit-1 --cancel
```

The CLI prints the operation ID to stderr on submission. Supply your own ID before a call that might
disconnect. A new command waits by default. JSON on stdout names the host, execution and phase, with
bounded combined output, exit code and limitations when available. An awaited nonzero exit also sets
the CLI status. A negative exit means no exit was observed. An uncertain outcome can have effects.
Inspect them before choosing a fresh ID.

In a held conversation the MCP tool `run_command` submits asynchronously by default.
Send `{"operationId":"unit-1","host":"vermissian","argv":["git","status","--short"]}`.
Read it with `{"operationId":"unit-1"}`. Add `"await":true` to wait or `"cancel":true` to stop.
A repeated submission with the same arguments recovers the command. Changing the request under that
ID is refused. IDs belong to the verified conversation and follow its moves. An owner outside Orrery
on the controller has a separate namespace. Steps and commissioned roles cannot use this authority.

The source is the session's recorded directory, optionally a relative MCP subdirectory, or the local
owner CLI's current directory. On the same host the command runs there and can change it. Across hosts
Orrery copies the Git checkout at staging, including history, index, unstaged edits and nonignored
untracked files. A nested working directory stays nested. Keep the source available through staging.
The destination copy is disposable. Its changes do not flow back. A cross-host command needs a Git
workspace. Avoid untracked credentials. Arguments are literal, stdin is closed and the worker uses
a reduced environment. Ordinary commands receive no Delivery bindings.

## Delivery

Mandatory checks, project preparation and role captures default to the Design's placement. Each attempt
records its host before dispatch. Inspect the attempt by ID through Delivery. A role can select an
approved override with the `host` field of `capture` or `retryChecks`. An owner can select a configured host on
a retry batch directly. Joining an existing retry keeps its original placement. Installed executable
verification remains on the confirmed publication machine.

```json
{"designId":"example","generation":"1","operationId":"retry-unit",
 "retryChecks":{"observations":["check/fixed/0"],"host":"vermissian"}}
```

In the owner's environment control, `commandHosts` lists additional destinations roles may select.
`bindingHosts` separately authorizes sending this profile's private files and values to specific
remote hosts. Both lists default to empty and must come from the owner. A tracked recipe cannot add
either grant. Placement alone cannot export private bindings. Keep the complete approved recipe when
rebinding and assess existing checks as described in [durable execution](delivery/durable-execution.md).

Clean checks and base comparisons run in separate linked worktrees with the selected commit's history.
Role preparation uses the Design's prepared path on the selected node, which must allow that directory.
A capture on the role's own machine uses its live workspace. An override takes a disposable snapshot
and prepares dependencies there. Dirty captures identify HEAD and record their limits. Only the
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
