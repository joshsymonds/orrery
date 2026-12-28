# Guarded operations

[Delivery specification](../delivery.md) · Behavior of `internal/delivery/rollout.Ledger` and the controller around it,
26 December 2026.

This page covers the optional guarded route and recovery of existing operations. A
[delegated Shipper](operator.md#delegate-delivery) can run commands directly without a binding,
transition or effect grant.

A Release can include work that is no file on a path: a push with its tag, a workflow that also migrates a database, a
service switch on another machine. Each such step is one **transition**. A project keeps its own commands. Orrery decides
whether one may run now, runs it once, and establishes by separate reads what it did. The
[file rollout](shipping-effects.md) stays as it is for executables on this host, and one Release can have both.

A Shipper proposes a transition with the action `transition` of `delivery_act`. A proposal needs no permission and grants
none. The operation then waits until the owner permits its effects, and runs by itself.

## What the owner can rely on

- A plan names every effect of a command, the indirect ones too, each with the state it may replace. A command that is
  approved with an effect the plan leaves out is refused.
- Approval of a command and permission for its effects are separate. A plan without permission is investigated and shown.
  It writes nothing.
- Permission, holds, windows, expiry and a [pause for changed instructions](shipping-guidance.md#for-the-shipper) are
  checked before the intent is recorded and again at the dispatch. The host that runs the command refuses to start it
  after the permit has ended.
- A Release that no queue admits waits for the project's mandatory local checks before each write, as one in the queue does.
- One operation at a time can change a resource, across Releases. The others wait and then look at what is there.
- A hold concerns the resources that it names. Other operations of the same Release go on.
- A confirmed write is never repeated. One whose result is unknown is not repeated unless it is known to be over and
  safe to run again.
- Each resource gets its own receipt from its own read. Health is separate. A Design records **Released** once its required
  files and resources have receipts. A resource is owed even before a Shipper proposes its operation.
  Restoration reverses only the receipts of the resources it puts back. Nothing here sets **Delivered**.
- What lacks a permission or stops is an incident. It reaches the owner's devices once, with the choices that Orrery can
  carry out, such as exactly the missing permission.

## Approving a command

A binding is a command that may be used. It is either in `bindings` of the agreed `.orrery/shipping.json`, or in the
`binding` of an owner instruction, which goes first. Its files come from the agreed policy revision, never from the
Candidate. An instruction can name another full `revision`. It counts for its own Design, for a combination that has work of
that Design, or with `repository` for the project. The latest one goes first.

```json
{"bindings": [
  {"id": "deploy", "command": ["./ops/deploy"], "host": "builder", "enforces": true, "synchronous": true,
   "writes": [
     {"kind": "service", "id": "*", "action": "deploy"},
     {"kind": "database", "id": "main", "action": "migrate", "optional": true}]},
  {"id": "version", "command": ["./ops/version"]}
]}
```

| Field | Meaning |
|---|---|
| `host` | Where the command runs. The resources can be anywhere. Without it, the controller's host. |
| `writes` | Every effect the command can have. `id` can be a pattern. An `optional` one depends on the arguments. Without `writes` the command only reads, and only such a command can serve as a read or a probe. |
| `enforces` | It changes nothing unless each resource holds the state it was told to expect. A command that writes must state this. |
| `synchronous` | Its writes have ended when it has. Exit 75 takes that back for one run: the command could not learn its own result, and its writes may go on. |
| `repeatable` | A second run for the same operation has no second effect. |

A write can name what it `exposes`: `"exposes": [{"resource": "service:api", "how": "an ordinary switch"}]` says that this
resource can take the new state up without the Release. When the Release stops, the incident names each one at risk until the
write is taken back.

The last three are promises by whoever approves the command. Orrery cannot check them, so read the command first.

## Permitting effects

```sh
echo '{"designId":"list","generation":1,"operationId":"go","shipping":{"text":"Deploy the API and migrate","effects":[{"action":"deploy","kind":"service","id":"api"},{"action":"migrate","kind":"database","id":"main"}],"until":1798200000000}}' | orrery delivery control
echo '{"designId":"list","generation":1,"operationId":"wait","shipping":{"text":"Not during the demo","hold":true,"effects":[{"action":"deploy","kind":"service","id":"*"}]}}' | orrery delivery control
```

An `effects` grant covers the Design, one `change`, or the project with `repository`. A shared Release needs permission for
each Change served by that destination. Intermediate effects, such as advancing a pin, still need permission from
all applicable members. A Design whose audience defers or excludes the resource supplies no permission. If none
wants it, nothing is written. A revoked or expired destination grant still blocks a write there.
A grant with `destination` permits nothing elsewhere. With `hold` the same field holds back only those effects. A hold with
`destination` `service:api` covers the resource whatever the action. A `*` in a grant stays within one part of a path, so `*` does not permit `group/api`. In a hold it
covers that too. None of these puts a project in the release queue.

An agreement or a `grant` can name such a resource as a destination, without an artifact. That says where the work goes.
It permits no effect. If the [policy](shipping.md#the-policy-file) lists the resource too, the release queue combines work
for it and has the exact revision accepted before anybody plans an operation. Otherwise each accepted Candidate ships alone,
and a project that signs, or whose main moves, has to prepare its commits itself.

The action `restore` is reserved. Only a transition that `restores` another uses it, so a grant to deploy never covers it.

## What the project's command receives

The arguments of the plan follow those of the binding. The rest comes in the environment, and nothing on stdin:

| Variable | Use |
|---|---|
| `ORRERY_OPERATION` | The identity of the operation. It stays the same after a restart and on every retry. Give it to an external system that can recognize a repeated request, or record it with the result. |
| `ORRERY_INCIDENT` | The ID that the incident has if this attempt stops. Another attempt after an answered stop has another one. A watch of the project's own that reports under it tells the owner once. Empty in a restoration by the host. |
| `ORRERY_CHANGES` | JSON: `[{"kind","id","expect","desired"}]`. **Compare `expect` in the write itself**, for example with `git push --atomic --force-with-lease=REF:EXPECT`, a conditional request or a transaction. A check before the write leaves a gap. A restoration gets the same resources in its own direction, whoever runs it. |
| `ORRERY_START_BY` | Unix seconds. Begin no write from this moment on. Check it last, after any slow preparation. |
| `ORRERY_SUBJECT` | The accepted revision or package digest. |

`ORRERY_START_BY` is always set. It is the earliest of one minute after the permit (or the plan's `startSeconds`), the end
of the owner's grant, and the plan's `expires`. The host checks it twice, when it takes the command and after it prepared
the files. A tool that reads some other form, such as JSON on stdin, needs a small adapter in the project:

```sh
#!/bin/sh
set -eu
plan=$(render-plan "$ORRERY_OPERATION" "$ORRERY_CHANGES")   # the project's own format
[ "$(date +%s)" -lt "$ORRERY_START_BY" ] || { echo "too late, nothing written" >&2; exit 1; }
printf '%s' "$plan" | exec ./ops/apply
```

Exit 0 is no proof. Orrery reads each resource afterwards with the read binding of the plan. It takes the whole output as
the identity, or one group of a `pattern`.

## A transition

The Shipper reads the approved commands and their effects with part `assurance`, and names them by `id`. The controller
fills in each definition, its revision, its environment and the policy version, and then nothing in it changes.
`rollout.Transition` is the full form. The answer is the operation's identity. A Shipper that waits for it is resumed when
the operation is done or stopped. If the Release has a plan, a write waits for the claims that its step requires.
Name that `step` when several change the same resource: without it the write waits for the claims of all of them.

| Part | Meaning |
|---|---|
| `changes` | Each resource with `action`, `expect`, `desired`, its `read`, and `indirect` for a side effect |
| `after` | Transitions that must be confirmed and healthy. They, and whatever replaced them, are read again just before the dispatch, and probed again unless their health was judged in that same pass. |
| `step` | The step of the plan that this carries out. It has to change every resource of `changes`. |
| `probes` | Health checks by read-only commands |
| `told` | A command with read-only access to rollout resources. It prints `told` when an independent watch already told the owner of a stop. It is asked before the owner is paged, with the `ORRERY_…` variables of the operation. A delivery receipt makes the inbox alert quiet. A watch can record the handoff of paging responsibility for that incident. `pending` defers this page while the watch delivers. Orrery asks again. Any other answer or no answer in 15 seconds pages the owner. |
| `replaces` | The refused or incomplete transitions that this one continues, as a list. The old intents stay on record. If the host of an old command still watches over it, that watch ends first. |
| `restores` | The confirmed transition that this one undoes. It may replace only exactly what that one left, and put back only what that one replaced. Another state is an operation of its own. |
| `reverses` | The confirmed transition that this one undoes by a new state, after others have built on it |
| `expires` | The end of the operation, however long the grants last. An expired one is over, and needs a replacement. |
| `recovery` | What the command's host does if the controller does not come back |
| `deadlineSeconds` | The limit of the command, of the time in which its result has to be readable, and of one whole verification, however many probes and repeated looks that has |

Without `apply` a transition only establishes that a state is there. A change can name a state that its resource should
keep, with `expect` equal to `desired`, beside another one that differs.

While a restoration is not confirmed, it holds back the operations that share a resource with it or that build on what it
undoes. Others of the same Release go on.

**Undoing something after others have built on it is a new operation, not a restoration.** If a published pin has to go back
after the branch has moved, `restores` is refused, because the resource no longer holds what the first transition left.
Plan a forward commit on the current head that `reverses` the first one. It needs an action of its own, such as `reverse`,
in the binding and the grant, so that the permission to publish does not cover it. It is read back like any other, and the
audience no longer counts as served. A plan that would put back exactly what an earlier transition replaced is refused
unless it `restores` that one.

When the Candidate needs a correction, its Release goes no further. As long as something of it is still in place, its Shipper
stays able to propose either of these, each with a permission of its own.

## When it stops

`orrery delivery inspect` with part `releases` lists the `transitions` of each Release with their state, readings,
grants and receipts. `next` names what a decision can do now:

| `next` | `rollout` with `transition` | Effect |
|---|---|---|
| `retry` | | Looks again. The command runs again only if it is over and `repeatable`, also after its host restored the earlier state. If its host could not tell the health, and the desired state is there, the probes decide now. |
| `verify` | `"verify": true` | Runs the probes of a confirmed transition again. It cannot write. |
| `settle` | `"settled": "OBSERVATION"` | Records an Observation, made after the command, that shows it can have no further effect. Orrery records a final reading before freeing the resources. A complete reading clears the write stop and leaves any required probes to run. A failed probe has its own incident. Partial or unreadable effects keep the uncertainty on the Release. A successor must check its own preconditions. |
| `replace` | | A new transition with `replaces` |

Settlement needs the original resource claim. An ended synchronous command has already settled even if its
effects are uncertain. A new settlement is refused before any reading.

The controller records which claim to release with the result that ends it. After a restart it finishes that release
even if work is paused or the transition is complete. This needs no new permission or repeated decision. A retry
uses a distinct claim so that replaying the cleanup cannot free it. The external operation ID stays the same.
Before withdrawing or replacing an unwritten Release, the controller frees any claim whose result is already
recorded. If interrupted between those saves, it repeats cleanup from the original ledger. A pending dissolution
prevents a new dispatch even if the Design recovers first. Readback continues until the controller can distinguish
a completed write from a command that missed its target.

After a claim ends, a retry must acquire the resources again before reading them. An installation
found then can satisfy the target, but the earlier command gets no credit for changing it. Existing receipts stand.

`verify` works for a file rollout too, without `transition`.

A reading that fails is repeated until the deadline before anybody has to decide. A command that its host could not start
three times in a row stops, because its plan or its host has to change. If a Release is followed by another one while an
operation may still write, the next Release goes on with it, so it is still read back and can be settled there.

## Without the controller

A command that switches the controller itself needs a `recovery`: a time limit, a health check, and optionally a command
that restores together with a check that the earlier version still works with what is stored. The restoring command is held
to the same rules as any other that writes. All of it travels with the
command. If the controller does not judge the result in time, the host does:

- The health check passes: nothing happens, and that is recorded.
- It fails and `restore` was permitted when the command was dispatched: the host restores what the restoring command
  covers, if each of these resources still holds what the command wrote and the compatibility check passes. Any other
  effect stays, and keeps its receipt.
- It gives no result: it timed out, could not run, or exited with 0 and printed nothing. Health is unknown. The host
  changes nothing, whatever was permitted, and records that somebody has to look. So a health command that cannot tell
  has to print nothing and exit with 0.
- Otherwise it changes nothing and records why.

When the controller returns, it stops the transition with what the host recorded. A write that is in place keeps its
receipt, and its health is examined again once somebody has answered the stop.

The permit has to last until the restoring command starts, after these checks. A restoring write may begin within the plan's
`startSeconds` when that is longer than a minute, and never after the permit has ended. The host asks the health check once
more after it restored. That check looks for the new version, so the record quotes what it reported instead of calling the
earlier version unhealthy.

Either the controller or the host judges, never both. The owner can ask on that machine at any time. This needs no
controller, and is refused in an Orrery session:

```sh
orrery delivery recover operation-3f…-1             # what this host knows
orrery delivery recover operation-3f…-1 --restore   # put the earlier state back now
```

`--restore` keeps the same conditions, except that asking is the permission. It is refused once the controller has judged
the command, even if the host judged first, while the host acts on it, and after it succeeded. The owner checks again under the command lease. The controller waits for an owner already holding it. A host that died while it
acted does not stand in the way. The controller takes over whatever was recorded when it returns.

A command that its host has not started, because its permit or deadline ended first, releases its scratch and checkout, and
nothing is restored. A checkout that a recovery left behind is kept for inspection and does not block a later one.

## For the controller's callers

| Call | Use |
|---|---|
| `Controller.planTransition` | The Shipper's action. It freezes and records a plan. The next pass carries it out. A repeated proposal under a new request ID answers with the same operation, also while that runs or once it is over. It changes nothing. One with other content is refused. |
| `Controller.decideTransition` | Carry out a `rollout` decision that names a `transition` |
| `state.credit(release)` | Judge a Release of guarded operations by its receipts and the audience |
| `Release.transitions`, `Release.attempts` | The view and the receipts |
| Observations with origin `operation` | One for each receipt and health result, under the ID of its event. One of a failed verdict never has exit code 0, and one of an unknown verdict has none. |

A Release of a closed Design still learns the result of a command that was under way, and starts nothing. It also finishes
judging one that has a `recovery`, which ends the host's watch and gives the resources back.

## Limits

- A hold that lands after a command was handed over stops nothing. `startSeconds` bounds that gap. A host that cannot
  prepare the files in this time does not start the command, so a slow environment needs a larger value.
- The start limit is compared with the clock of the host that runs the command.
- The operations of one Release are carried one after another. A host that is away holds up only its own, but a command that
  runs long delays the looks at the others, so give their verifications a deadline that allows for it.
- Orrery serializes its own controllers. Against anybody else only the comparison in the write itself protects.
- A plan or a decision about operations waits up to 30 seconds while one of the same Release runs, and is refused then. A
  transition cannot name a file destination in `after`.
- Whether an action has an honest name is a matter of judgment. A reversal that the plan does not call one, and that
  creates a new state, is covered by a grant to publish.
- The recovery's commands run on the command's host, from the same revision and environment.
- The output of a read mixes stdout and stderr. Use a `pattern` where a tool prints more than the identity.
