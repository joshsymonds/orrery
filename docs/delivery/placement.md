# Placing a Design on a fleet host

A new Design records the canonical `hosts.toml` default at its first draft or agreement.
Without a default it selects the controller. Discovery, including independent acceptance,
already uses that selection before the first agreement. Preparation, Director, Engineer
and Review keep it across restarts and configuration changes. Older Designs with no
placement continue on the controller. Command packing remains a separate opt-in.

During recovery, the controller releases the Design lock while it transfers remote workspaces,
collects returned commits or copies inputs for a notice. You can inspect or pause the Design
during a transfer. If a decision changes the Design, the controller checks the latest state
before launching work, recording a return or delivering the notice.

Inspect `placement.host`, `reason`, `status` and `observedHost` together. If the selected
node is offline or refuses a workspace before the step starts, restore access to the
node or checkout. This includes loss of contact or a missing checkout during the Step's directory and Git
checks after transfer. The queued invocation keeps its ID until a Step is recorded. Once
recorded, the Step owns the outcome and cannot be launched again by a placement retry. An owner can also move an idle
Design, including a draft at generation zero, to another configured host. The controller's
own name selects local execution. Check the destination's roots before moving.

In the originating conversation, say “Move Design list to build.” The conversation reads
`delivery_inspect` first. With generation 1 and version 18 its `delivery_control` call looks like this.

```json
{"designId":"list","generation":1,"expectedVersion":18,"operationId":"place-on-build",
 "ownerInstruction":"Move Design list to build.","moveHost":"build"}
```

An explicit move names the configured host. If the Design changed, inspect again and check the decision
against what changed. To move the chat itself use [session placement](../session-placement.md).
The private command remains available.

```sh
vada delivery move list --host build
echo '{"designId":"list","part":"index"}' | vada delivery inspect
```

The CLI reads the agreement generation and issues one owner Control operation. The equivalent JSON
for a caller managing its own stable operation IDs is

```sh
echo '{"designId":"list","generation":1,"operationId":"place-on-build","moveHost":"build"}' | vada delivery control
```

The Design keeps its identity, agreement, execution intent, outstanding notices, retained revisions,
Review records, applicable checks and grants. A move grants no project bindings or publication rights.
Existing command attempts keep their hosts and receipts. Inspect the command attempt for its actual
host and outcome. New role preparation and checks use the Design selection by default. A workspace
capture follows its invocation.

When all members of a shipping batch selected the same host, a new combination starts with that
selection. It records where its own work runs. Moving the combination later leaves the members alone.
Without a shared selection, the combination uses the usual new Design default from `hosts.toml`,
or the controller if no default is configured.

## Moving a correction

1. Pause to hold new work. Let live roles finish or use the existing owner stop control and wait for
   their returns. Finish any active role preparation. A move refuses a live role, including a step
   already launched but still recorded as queued after an interruption.
2. Inspect the Change revision, stopped invocation, Findings and outstanding notices. Only committed
   work is portable. Scratch edits stay in the original checkout. Move the existing Design.
3. Resume explicitly when ready. For a stopped Engineer use the existing owner retry with the stopped
   invocation ID, or replace the Engineer by Change ID. A move alone never retries a stopped role.
   A queued role can proceed on resume without a retry.

```sh
echo '{"designId":"list","generation":1,"operationId":"resume","execution":"EXECUTION_INTENT_ACTIVE"}' | vada delivery control
echo '{"designId":"list","generation":1,"operationId":"continue-render","replaceEngineer":"render"}' | vada delivery control
```

## What to inspect

The Design's `placement.host` is the requested host. Status `selected` means the policy was recorded.
`observedHost` records the most recent observed role start and can still name the previous host.
`started` records a launch observation. Each new invocation records its own host and workspace.
Earlier records can lack a host. A waiting status identifies a placement or retention problem.
Use the work and history views for individual outcomes and the environment view for prerequisites.

An unknown destination is refused. A configured host can be selected while offline. Recovery retries
the reserved work on contact or a later scan, without substituting the controller. If a node disappears
during return, restore it and its checkout so the controller can retain the commit before sealing
the invocation. Restore a replaced source or explicitly approve the environment again. Keep the
[execution profile and command records](durable-execution.md) across restarts.

## Checkout and authority

The node must allow the absolute Delivery directory under the controller's configured state path
on that machine. The node needs Git, the chosen model tools and the approved project environment.
The controller keeps the agreed source. Static Reviewers on the same host share one read-only
checkout per source repository and exact commit. A remote reader uses the transferred repository
directly. Each reader keeps its own session, checkout fingerprint and evidence. The controller checks
open step records before cleanup so a restart or a held reader preserves the snapshot.
Writers, experimental execution and other remote roles keep private repositories and linked worktrees.
Prepared trees use the preparation execution ID.

At handoff, a prepared remote role or a new reader of a shared snapshot gets the controller's local
tags on the selected commit and its ancestors. This includes tags added since preparation. A replacement
Engineer correcting a Candidate starts from the reviewed revision. A pending return remains available by
commit ID without bringing in tags unique to that later history. Use `git tag --merged HEAD` in the
checkout to inspect the applicable tags. A conflicting tag stops placement for inspection, even when
both tags point to the same commit. Vada neither fetches tags from a remote nor selects a release version.

The Director and independent Review roles run read-only. Mapping, discovery, materiality,
verification, assessment, convergence and closure use the native Review handoffs. Remote role tools require a
node that authenticates the calling holder and a matching active step on the admitted host.
Private agreement and owner controls stay on the controller socket. A node-verified conversation
can submit a Design and use [scoped controls](durable-execution.md#control-from-the-conversation)
through the relay. The controller rechecks the session and the current owner instruction.

The controller verifies ancestry and ownership against retained commits. Assignment contributions
and integrated Changes are transferred into the Engineer's repository for assembly. Returning work
does not check out a new revision in the owner's source. Cleanup waits for workspace captures and
keeps dirty or unverified checkouts for inspection. Copies retain the original tag names and object IDs
so unchanged release tags allow cleanup. Changed or additional refs preserve the copy. Cleanup is best effort. A disconnect can leave
a worktree and its adjacent `-source` repository. Verify retention and inspect both before removing
leftovers. Placement does not change publication destinations.
