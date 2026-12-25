# Shipping across Designs

[Delivery specification](../delivery.md) · Running behavior, 24 December 2026.

A project that states a shipping policy gets one release queue per repository. Orrery decides from the current
records which accepted Candidates ship next, when, and why. The Shipper carries out that decision. Each Director
still judges fulfillment alone.

| Read | For |
|---|---|
| This page | The policy file, the owner's controls, what each role sees and the limits |
| [Selection](shipping-selection.md) | How work is ordered, how long it waits and when a batch freezes |
| [Acceptance and assembly](shipping-acceptance.md) | What makes a combination accepted, and how a conflict is corrected |
| [Artifacts](shipping-artifacts.md) | Trusted packages and shared builds |
| [Publication and rollout](shipping-effects.md) | Guards, health checks, uncertain writes and rollback |
| [Journeys](journeys.md#shipping-acceptance--24-december-2026) | The evidence |

## Projects without a policy

A project that never enters the queue ships as before. Each accepted Candidate with a destination starts its own Shipper
at once, by itself. No health check runs. A revoked or expired grant still stops a write.

An owner instruction or a relation between Changes puts the whole repository in the queue. **Its work then waits until a
policy defines the publisher, the health checks and their deadlines.** The view shows the blocker `publisher` with `no
shipping policy`, and no Shipper starts. A grant authorizes a destination and defines none of this. Withdrawing the
instruction, or closing the Design that recorded the relation, ends that constraint but leaves the project in the queue.
To release the work, commit a policy and agree a Design with a destination on a base that has it.

A Release that had already started is refused at its next write. If it wrote nothing, the queue ships it again under the
policy. If it had begun to write, it keeps its receipts and finishes without the policy's health checks once a publisher
is defined.

## The policy file

Track `.orrery/shipping.json` in the project. Orrery reads it **at the base of an agreed Design**, never from a
Candidate, so a Candidate cannot widen its own permissions. The newest agreed base that descends from the one in
force supplies the policy for the whole repository. The view names its Git blob as the version.

```json
{
  "waitSeconds": 1800,
  "limit": 3,
  "windows": [{"days": ["mon", "tue", "wed", "thu"], "start": "09:00", "end": "16:00", "zone": "Europe/Berlin"}],
  "base": "refs/heads/main",
  "interface": [{"id": "wire", "command": "./check-wire", "assertion": "Client and server read the same fields"}],
  "stages": [
    {"name": "canary", "destinations": [{
      "path": "/srv/canary/app", "publisher": "local-executable", "approvals": ["grant"],
      "verify": {
        "running": {"pidFile": "/srv/canary/app.pid"},
        "checks": [{"name": "smoke", "argv": ["/srv/canary/smoke"], "expect": "ready"}],
        "deadlineSeconds": 120, "retrySeconds": 10
      },
      "rollback": {"approvals": ["owner-rollback"], "verify": {"running": {"pidFile": "/srv/canary/app.pid"},
        "checks": [{"name": "smoke", "argv": ["/srv/canary/smoke"]}], "deadlineSeconds": 120}}
    }]}
  ],
  "artifact": {"configuration": "release", "build": "make dist", "output": "dist/app", "trusted": "/srv/packages"},
  "hosted": [{"id": "ci", "command": "scripts/hosted-ci.sh"}]
}
```

| Setting | Meaning | When it is absent |
|---|---|---|
| `waitSeconds` | The longest that ready work waits for a companion somebody named | No wait |
| `limit` | The most entries in one batch | No limit, but see `interface` |
| `windows` | When a write may start | Always |
| `base` | The full name of a ref whose commit a Candidate must contain | The revision last released from here |
| `interface` | Checks that exercise combined sources together. Without one, batches hold one entry. | One entry |
| `stages` | The [destinations](shipping-effects.md#a-destination) in rollout order. The path identifies one, and `id` is optional. Leave out `expect`: Orrery reads it. | No publisher, so nothing ships |
| `artifact` | How to get an executable Git does not track. `trusted` is a directory of accepted packages named by their SHA-256. | Only a tracked executable ships |
| `hosted` | Commands that run beside the rollout and never hold it back | None |

`"approvals": ["grant"]` is satisfied by the publication grant of every Design in the batch. Any other name needs an
owner instruction with that name in `approve`. An unknown setting makes the whole policy invalid. Work then waits, and
the owner of each accepted Candidate gets a notice.

The policy's commands run as the controller user on this host. Agree only on bases whose policy you trust.

## The owner's controls

All go through `orrery delivery control` with the usual Design, generation and operation ID.

```sh
echo '{"designId":"list","part":"shipping"}' | orrery delivery inspect
echo '{"designId":"list","generation":1,"operationId":"freeze","shipping":{"text":"Nothing before the demo","hold":true,"repository":true,"until":1798200000000}}' | orrery delivery control
echo '{"designId":"list","generation":1,"operationId":"thaw","shipping":{"text":"The demo is over","withdraw":"freeze"}}' | orrery delivery control
echo '{"designId":"list","generation":1,"operationId":"urgent","shipping":{"text":"Ship outside the window","ignoreWindows":true}}' | orrery delivery control
echo '{"designId":"list","generation":1,"operationId":"back","rollout":{"candidate":"fixed","reason":"Smoke fails","rollback":["/srv/canary/app"]}}' | orrery delivery control
```

| Control | What it does |
|---|---|
| `shipping` | One instruction: `hold`, `waitSeconds`, `limit`, `windows`, `ignoreWindows` or `approve`. It covers the Design, or one `change`, one `destination` or, with `repository`, every Design of the project. `from` and `until` bound it in Unix milliseconds. `withdraw` ends an earlier one by its operation ID, or by its ID in the view, such as `list/freeze`, from another Design. |
| `grant` | As before. `expires` ends it at a time. `revoke` removes authority for the named destinations. |
| `rollout` | Answers a stopped rollout. Without `rollback` it looks again, repeats a failed build or retrieves a named package again. None of these happens without a decision. With `rollback` it restores those destinations, once their own approval is there. |

The view shows for each target what is Ready and Coming, with exact Changes, blockers and dependencies. It gives the
decision, the reason, the rules with their sources and the next wake time. Under `batches` it shows members, receipts,
health, and the builds, checks and Reviews that a combination took, for every unfinished batch and the latest ten. `obligations` lists what every open Design of the
repository still owes. A conversation that owns one Design can read this view, so it can see the names of others there.

## What the roles do

- **A Director or an Engineer** records with `relate` that a Change ships with another (`companion`), after it
  (`requires`) or apart from it (`conflicts`). Orrery infers no relation from timing or file names.
- **An Engineer or a Shipper** reads what a Candidate lacks with part `acceptance` and its ID, and asks for it with
  `request`. A repeated request starts nothing.
- **A Shipper** starts when a write is permitted, not when the work is accepted. One `publish` carries the plan as far
  as it can go, through every stage. Orrery continues after a wait without another model turn. For a stopped rollout
  the Shipper has `rollout`, within the approvals that exist.

## Combinations

Two accepted Candidates that were never tried together become a new Candidate, with the batch as its record. Read it
under the batch ID, such as `ship-1f0c…-batch-2`. It owes every check of its sources and the policy's interface checks,
and gets one bounded Review with no more allowance than its sources have left. The sources keep their acceptance.

A merge conflict or a failed check starts **one** Engineer on the combination. The sources' Engineers are not
disturbed. The correction needs its own checks and verdict. Nobody directs a combination, so what its Engineer cannot
decide goes to the owner and shows under the batch as `notices`.

A single Candidate also goes through this when the target moved past its base. Candidates never share a batch if they go
to different destinations, deliver different files, were checked in different environments or belong to one Design.

## One Release for several Designs

The record that ships a batch holds the one Release. Every other member Design gets the same receipts, with the same
effect IDs, each in its own commit. A restart in between continues with the Designs that lack them. **Released** and
health are separate facts. Each Director is started once, reads both and decides for its own Design. A receipt or
hosted result that arrives after Delivered is added to the history and starts nothing.

## Hosted checks

A `hosted` command starts with the rollout, on a clean checkout of the released revision. A failure goes to the Engineer
who assembled the Candidate, with the tested revision. For a combination that is the last source in the batch. Every
mandatory check of the agreement still has to pass before anything is written.

This repository's own policy runs [`scripts/hosted-ci.sh`](../../scripts/hosted-ci.sh), which follows the GitHub run of
the revision. It defines no stages, so Orrery cannot publish itself until the owner adds a publisher that can.

## Limits

- `local-executable` on the controller's host is the only publisher. The journeys use separate directories as hosts.
- A repository is recognized by the exact path in the agreement. Two checkouts of one project are two queues.
- A batch competes for its first destination in stage order. Windows apply to the batch, holds to each destination.
- A named package is tied to its source by the Engineer's submission and the Review. Orrery verifies its digest only.
- A moved base is noticed at the next record change or before a write. No ref is watched.
- `Equate`, which records that evidence covers a changed subject, is not offered to roles. A changed subject gets fresh checks.
- Finished batches stay in the queue's record. Nothing prunes them, or the packages kept for rollback.
