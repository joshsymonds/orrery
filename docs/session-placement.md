# Placing an ordinary headless session

An explicit host wins. Otherwise a new conversation uses the controller's `hosts.toml`
default or, if unset, the controller. A new remote default must admit the requested
directory. Restore the host or directory and retry with the same request ID, or choose
a host explicitly. Existing sessions and their replies retain their recorded host.

A standalone step uses its explicit host, configured default, caller host or controller
in that order. A schedule created by an owner without a creator, project host or host
override records the configured default for its runs at creation. The project still
determines who can manage the schedule. Creator locality, explicit destinations and
existing schedules keep their selections.

## Moving a session

Ask in the conversation, for example “Move this conversation to builder.” The conversation calls
`session_inspect` and then `session_move` with its own ID, `host`, `expectedGeneration`, a stable
`operation` and the latest direct owner message verbatim as `ownerInstruction`. Name the destination
and any harness or model changes in the instruction itself. A separate question can accompany the
move, but names appearing only in the question cannot select a destination.
The session and host are authenticated. A quoted instruction, a
different session, a changed request on retry or another move from that same message is refused.
After an interrupted response inspect the actual and desired placement before requesting anything else.

The private controller socket also supports these commands, which return JSON.

```sh
vada session inspect "$id"
vada session move "$id" --host builder
vada session move "$id" --host builder --harness codex --model "$model"
vada session inspect "$id"
```

The ID continues to name one conversation. A move accepts a desired placement asynchronously.
A successful command means the intent was recorded. Inspect again to see the outcome.
The owner can replace a harness on the same host. An explicit harness or model selects
a fresh thread using the same routing rules as session start. With neither override, the
session keeps its selection. A move between machines always starts a fresh thread on next
input because a native thread ID alone proves nothing about portability. On the same host
without overrides the saved native thread is reused when present.

These controls exclude panes, steps and Delivery roles. Use the Design controls for Delivery.
The public serve API and the CLI's URL mode do not expose moves. All participating nodes,
the controller and the MCP binary must support placement generations.

## Reading status and changing a decision

- `actual` and `actualGeneration` name the last installed workspace and selection.
  The actual model can change when the provider reports the model it used. `state`
  and `stateReason` are the last session records. `reachable` is the current host report.
  None of these fields proves that files on an unavailable host are intact.
- `desired`, `generation` and `operation` identify the requested change. The new
  directory is filled in at cutover. Each CLI invocation inspects first, chooses one
  operation ID and retries with that ID and expected generation. A separate invocation
  is a new decision. Repeating the latest operation with identical arguments returns
  its receipt. An old expected generation cannot replace newer intent.
- `pending` waits for safe transfer. Read `reason` and `queued`. A known offline host,
  a remaining holder, an unanswerable adoption or a failed copy leaves the source assigned.
  Unknown destinations are refused before draining. Answer open questions on the same
  session as usual. The old process can already have stopped.
- **To withdraw a pending move**, run `vada session move "$id" --host ORIGINAL`
  with the host in `actual` and no overrides. To redirect it, name another allowed host.
  Both supersede the pending generation and retain queued input. The original source
  must still be safe to use. An obsolete transfer cannot install its result.
- `starting` means the placement and input ledger have switched together. Wait for this
  transition to finish before another move. `placed` means the workspace is assigned.
  Idle sessions stay idle. No synthetic prompt is sent. Check the session state for
  provider startup failures. Ordinary session recovery governs a recorded launch.

The standalone owner MCP table offers `session_inspect` and `session_move`.
Supply `id`, `host`, a stable `operation` and the inspected `expectedGeneration` for a move.
A held conversation can inspect itself and use `session_history` with positive `count`
and optional exclusive `before` sequence to read retained events newest first.
The controller verifies the caller against local holder ancestry or the node's verified claim.

## Safety and recovery

The manager drains the current turn, open requests, sends and background work, waits
for the outgoing pump and holder, and checks both host inventories. A move does not
answer a question or grant permission. Owner messages during transfer wait in durable
placement state under their prompt IDs. Cutover moves them into the ordinary owed-input
ledger with their write IDs. Cron, Goal and child deliveries wait for availability.
A controller restart restores pending intent and follows the normal holder adoption path.
Session-tagged MCP calls carry the installed generation. Cutover waits for admitted
actions and rejects stale callers. This assumes one active controller and cooperative
fleet agents. A generation is a freshness check, not an authentication secret.

The conversation, original prompts, Goals, budget, usage and child links keep their
existing store identities and retention policies. A fresh thread receives compact
opening, summary and recent reply excerpts with instructions to consult the retained
transcript and work receipts. Provider-private context is not copied. Normal turn and
Goal limits continue to apply. External effects without recorded receipts still require
verification by the owner or the continuing model.

Cross-host moves need a Git checkout, a writable authorized parent beside the source
repository and a writable first advertised destination root. The manager uses the
[portable Git transfer](portable-workspaces.md) twice. It retains an independent
source-side checkpoint beside the original checkout, then installs a separate checkout
under the destination root. Both paths include the session ID and generation. Nested
working directories retain their case. History, index, unstaged changes and nonignored
untracked files travel. Ignored files, credentials, hooks and repository-local settings
stay behind. Other processes must leave the source stable during capture.

`checkpoint`, `checkpointGeneration` and `checkpointRevision` describe the last successful
cross-host transfer. The revision identifies committed HEAD. The checkpoint directory
also contains the captured working files. A failed or superseded attempt and a same-host
replacement leave that record alone. Before the first successful transfer it is empty.
The checkpoint is a point-in-time copy, with no continuous replication or automatic
failover. A later edit may exist only on the active host. An unreachable or lost source
cannot be replaced on the strength of the checkpoint alone. Restore access and establish
holder safety first. A lost source with uncertain effects requires owner investigation.
Source workspaces, checkpoints and unused copies remain on disk for manual retention.
