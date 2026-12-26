# Guarded publication and staged rollout

[Delivery specification](../delivery.md) · Behavior of `internal/delivery/publication` and `internal/delivery/rollout`,
25 December 2026. These packages carry out a frozen Release on destinations of this machine. The controller decides what
is frozen, supplies authority and storage, and links receipts to Designs. It uses the rollout for projects with a
[shipping policy](shipping.md). Without one, the Shipper installs a tracked executable as the
[operator guide](operator.md) describes.

## What the owner can rely on

- A plan names, for each destination, its publisher, path, expected content, approvals, health criteria and deadline. A
  plan that leaves one undefined is refused before anything is recorded.
- A write happens only if the destination still holds the expected content and the controller has just permitted it.
- An intent is recorded before each write. After a crash the destination is read before anything is repeated. A confirmed
  write is never repeated.
- A later stage begins only when each earlier destination runs the accepted content and passes its checks in time.
  The healthy ones are checked once more just before the later stage first writes, so a check can run twice.
  Failure and missing evidence both stop the rollout.
- A rollback has its own approvals, receipt and verification. The failed attempt stays on record.
- **Released** means that each required destination was confirmed to hold the artifact. Health is a separate fact, and
  neither is fulfillment. There is no field for Delivered: that is the Director's decision.

## The controller's side

An `Engine` has a package `Store`, a `Clock` and `Hooks`. Its entire record is a `State`, plain JSON that the controller
stores and passes back.

| Hook | What it must do |
|---|---|
| `Save` | Make the State durable, and refuse a `Version` that is not one more than the version held. |
| `Permit` | Decide freshly whether one write may happen: grants, policy, window, hold, required checks, assembly and base. Return the approvals in force and when the permit ends. |
| `Retrieve` | Write the accepted bytes, from trusted storage or one shared build. A tracked executable needs no retrieval. |
| `Outside` | Optional. Run one activation or verification, which can last as long as its deadline. The controller lets decisions about the same Design go on meanwhile. |
| `Report` | Pass on a receipt, a health result, a stop or the Release. The same event ID returns until it is accepted once. |

`Permit` is asked twice for each write: before anything is prepared, and again after the intent is saved, with only the
write left to do. A `*RefusalError` can carry the next opening. Anything the controller does not require, such as hosted
CI that is still pending, is simply not a reason to refuse.

| Operation | Effect |
|---|---|
| `Start` | Records a plan. The same plan returns the existing State. A different plan for a started Release is refused. |
| `Advance` | Goes as far as is possible now, then returns with the rollout complete, stopped or waiting. |
| `Retry` | Answers a stop. The next `Advance` examines the failed or uncertain part again, with a new deadline. After a stop because the destination had changed, it expects what the destination holds at that moment. With `Verify` it repeats the health checks of confirmed destinations and leads to no write. |
| `Rollback` | Requests that named destinations be restored. Nothing more is published for this Release. |
| `ReadBack` | Establishes the result of a write that is unknown, and writes nothing. It serves a Release that may not go on. |

`Advance` does not sleep. Call it again at the earliest `Wait.Until`, or when the cause of a wait may have changed: a
grant, a hold, a destination that is back. After a restart, call it with the recorded State. A complete or stopped rollout
returns unchanged, without running checks. A decision has an ID, so a repeated request is harmless.

`State.Status()` is the view for people. This one shows a published Release that failed its health check:

```json
{"released": true, "health": "failed",
 "stop": {"destination": "workstation", "outcome": "failed", "reason": "health check smoke exited with 3"}}
```

## A destination

```json
{
  "id": "workstation",
  "publisher": "local-executable",
  "path": "/home/user/bin/example",
  "expect": "sha256:…",
  "approvals": ["owner-publish"],
  "activate": ["systemctl", "--user", "restart", "example"],
  "verify": {
    "running": {"pidFile": "/run/user/1000/example.pid"},
    "checks": [{"name": "smoke", "argv": ["/home/user/bin/example-smoke"], "expect": "ready"}],
    "deadlineSeconds": 120,
    "retrySeconds": 10
  },
  "rollback": {"approvals": ["owner-rollback"], "verify": {"…": "as above, for the earlier program"}}
}
```

- `local-executable` is the only publisher. It replaces one file in one step, in a directory this user owns.
- `expect` is a digest or `absent`. `publication.Look` reads the current one. It stays empty for a destination that is
  offline, and the first look that reaches it settles what is replaced.
- `optional` lets later stages go on while the destination is offline. A required one stays outstanding, holds back later
  stages and prevents Released until it returns. Offline means that the directory of the path is not there.
- `running` identifies the software in use. With `pidFile` the kernel's copy of the running program is hashed, so a process
  that survived the replacement is seen as stale. This needs a compiled program: for a script the kernel reports the
  interpreter. With `command`, the installed program itself is run and its content is checked before and after.
- `activate` runs once after the file is confirmed, unless the running process already has the content. If its result is
  lost, the running process decides. If that does not settle it, the rollout stops and only `Retry` runs it again.
- A check fails on a nonzero exit or on output without the expected text. It is unknown if it cannot finish or prints
  nothing where text was expected.
- The deadline runs from the first look and survives restarts. Ending a call is not a health result.

Plans, check output and activation output are kept in the State. Output is redacted and shortened. Arguments are not, so
keep credentials out of them.

## Uncertainty

| After a crash the destination holds | Conclusion |
|---|---|
| The new content | The write is confirmed. The receipt is marked `reconciled`. |
| The content recorded before | The write never happened. It is attempted again under a new permit. |
| Anything else | Unknown. The rollout stops, and nothing is overwritten. |

The conclusions hold because an intent is saved while the directory is claimed with a kernel lock. A second controller
finds either no intent, a claim it waits for, or a dead writer. `Save` also refuses an outdated record.

The lock binds publications only. A program that ignores it can still change the file between the last check and the
replacement, a gap of a few system calls. If another party restores the earlier content after a lost reply, the write
is taken for one that never happened, and is made again.

A receipt ID derives from the Release, action, destination and content. It is the same for each Design and after each
restart.

## Rollback

The content a publication replaces is kept in the Store when the plan defines a rollback. A rollback installs it again only
while the destination still holds this Release's content. It is refused where nothing was replaced, no rollback is defined,
or no effect is confirmed. If another destination has a publication with a lost result, the next `Advance` reads that back
without writing, so its outcome is on record too.

## Limits

- Remote hosts need an adapter. Offline destinations and separate hosts are exercised as directories on one machine.
- The Store never removes a package. The controller can delete those no open Release needs.
- Each digest has its own directory in the Store, so keeping one package does not hold up a rollout that needs another.
  Two rollouts that keep the same content at once still conflict: the second waits for its next `Advance`.
- Destinations in one stage are taken one after another.
- A verified destination is not watched afterwards.
