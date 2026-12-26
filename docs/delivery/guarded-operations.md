# Guarded operations

[Delivery specification](../delivery.md) · Behavior of `internal/delivery/rollout.Ledger` and the controller around it,
25 December 2026.

A Release can include work that is no file on a path: a push with its tag, a workflow that also migrates a database, a
service switch on another machine. Each such step is one **transition**. A project keeps its own commands. Orrery decides
whether one may run now, runs it once, and establishes by separate reads what it did. The
[file rollout](shipping-effects.md) stays as it is for executables on this host, and one Release can have both.

**Nothing in the running harness proposes a transition yet.** The Shipper's action for it belongs to the assembly of this
work. Everything after the proposal runs.

## What the owner can rely on

- A plan names every effect of a command, the indirect ones too, each with the state it may replace. A command that is
  approved with an effect the plan leaves out is refused.
- Approval of a command and permission for its effects are separate. A plan without permission is investigated and shown.
  It writes nothing.
- Permission, holds, windows and expiry are checked before the intent is recorded and again at the dispatch. The host
  that runs the command refuses to start it after the permit has ended.
- One operation at a time can change a resource, across Releases. The others wait and then look at what is there.
- A confirmed write is never repeated. One whose result is unknown is not repeated unless it is known to be over and
  safe to run again.
- Each resource gets its own receipt from its own read. Health is separate, and nothing here sets **Released** or
  **Delivered**.

## Approving a command

A binding is a command that may be used. It is either in `bindings` of the agreed `.orrery/shipping.json`, or in the
`binding` of an owner instruction, which goes first. Its files come from the agreed policy revision, never from the
Candidate. An instruction can name another full `revision`.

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
| `synchronous` | Its writes have ended when it has. |
| `repeatable` | A second run for the same operation has no second effect. |

The last three are promises by whoever approves the command. Orrery cannot check them, so read the command first.

## Permitting effects

```sh
echo '{"designId":"list","generation":1,"operationId":"go","shipping":{"text":"Deploy the API and migrate","effects":[{"action":"deploy","kind":"service","id":"api"},{"action":"migrate","kind":"database","id":"main"}],"until":1798200000000}}' | orrery delivery control
echo '{"designId":"list","generation":1,"operationId":"wait","shipping":{"text":"Not during the demo","hold":true,"effects":[{"action":"deploy","kind":"service","id":"*"}]}}' | orrery delivery control
```

An `effects` grant covers the Design, one `change`, or the project with `repository`. In a shared Release every member
Change needs one. With `hold` the same field holds back only those effects. A hold with `destination` `service:api` covers
the resource whatever the action. Neither puts a project in the release queue.

The action `restore` is reserved. Only a transition that `restores` another uses it, so a grant to deploy never covers it.

## What the project's command receives

The arguments of the plan follow those of the binding. The rest comes in the environment, and nothing on stdin:

| Variable | Use |
|---|---|
| `ORRERY_OPERATION` | The identity of the operation. It stays the same after a restart and on every retry. Give it to an external system that can recognize a repeated request, or record it with the result. |
| `ORRERY_CHANGES` | JSON: `[{"kind","id","expect","desired"}]`. **Compare `expect` in the write itself**, for example with `git push --atomic --force-with-lease=REF:EXPECT`, a conditional request or a transaction. A check before the write leaves a gap. |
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

`rollout.Transition` is the full definition. The controller fills in each binding, its revision, its environment and the
policy version, and then nothing in it changes.

| Part | Meaning |
|---|---|
| `changes` | Each resource with `action`, `expect`, `desired`, its `read`, and `indirect` for a side effect |
| `after` | Transitions that must be confirmed and healthy. They are read again just before the dispatch, and probed again after a wait. |
| `probes` | Health checks by read-only commands |
| `replaces` | The refused or incomplete transition that this one continues. The old intent stays on record. |
| `restores` | The confirmed transition that this one undoes. It may replace only exactly what that one left. |
| `expires` | The end of the operation, however long the grants last. An expired one is over, and needs a replacement. |
| `recovery` | What the command's host does if the controller does not come back |

Without `apply` a transition only establishes that a state is there.

**Undoing something after others have built on it is a new operation, not a restoration.** If a published pin has to go back
after the branch has moved, `restores` is refused, because the resource no longer holds what the first transition left.
Plan a forward commit on the current head as an ordinary transition. Give it an action of its own, such as `reverse`, in
the binding and the grant, so that the permission to publish does not cover it. It is read back like any other. A plan
that would put back exactly what an earlier transition replaced is refused unless it `restores` that one.

## When it stops

`orrery delivery inspect` with part `releases` lists the `transitions` of each Release with their state, readings,
grants and receipts. `next` names what a decision can do now:

| `next` | `rollout` with `transition` | Effect |
|---|---|---|
| `retry` | | Looks again. The command runs again only if it is over and `repeatable`. |
| `verify` | `"verify": true` | Runs the probes of a confirmed transition again. It cannot write. |
| `settle` | `"settled": "OBSERVATION"` | Records an Observation, made after the command, that shows it can have no further effect. This frees its resources. |
| `replace` | | A new transition with `replaces` |

`verify` works for a file rollout too, without `transition`.

## Without the controller

A command that switches the controller itself needs a `recovery`: a time limit, a health check, and optionally a command
that restores together with a check that the earlier version still works with what is stored. All of it travels with the
command. If the controller does not judge the result in time, the host does:

- The health check passes: nothing happens, and that is recorded.
- It fails and `restore` was permitted for every resource when the command was dispatched: the host restores, if the
  resource still holds what the command wrote and the compatibility check passes.
- Otherwise it changes nothing and records why.

Either the controller or the host judges, never both. The owner can ask on that machine at any time. This needs no
controller, and is refused in an Orrery session:

```sh
orrery delivery recover operation-3f…-1             # what this host knows
orrery delivery recover operation-3f…-1 --restore   # put the earlier state back now
```

`--restore` keeps the same conditions, except that asking is the permission. It is refused once the controller has judged
the command. The controller takes over whatever was recorded when it returns.

## For the controller's callers

| Call | Use |
|---|---|
| `Controller.proposeTransition` | Freeze and record a plan, under the Design's gate. Bindings are named by `id` only. The next pass carries it out. A repeated proposal is harmless. |
| `Controller.decideTransition` | Carry out a `rollout` decision that names a `transition` |
| `state.unconfirmed(candidate, audience)` | The resources of an audience without a standing receipt. Whoever resolves the audience sets Released from it. |
| `Release.transitions`, `Release.attempts` | The view and the receipts |
| Observations with origin `operation` | One for each receipt and health result, under the ID of its event |

A Release of a closed Design still learns the result of a command that was under way, and starts nothing.

## Limits

- A hold that lands after a command was handed over stops nothing. `startSeconds` bounds that gap. A host that cannot
  prepare the files in this time does not start the command, so a slow environment needs a larger value.
- The start limit is compared with the clock of the host that runs the command.
- Orrery serializes its own controllers. Against anybody else only the comparison in the write itself protects.
- A plan or a decision is refused while an operation of the same Release runs. A transition cannot name a file
  destination in `after`.
- Whether an action has an honest name is a matter of judgment. A plan that calls a reversal `publish` is covered by a
  grant to publish, if the binding allows it.
- The recovery's commands run on the command's host, from the same revision and environment.
- The output of a read mixes stdout and stderr. Use a `pattern` where a tool prints more than the identity.
