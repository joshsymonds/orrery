# Switching Vada's own hosts

[Delivery assurance](project-publishers.md) · Behavior of `scripts/delivery/fleet` and `.vada/helpers/fleet`,
25 December 2026.

`vada-fleet` distributes one Vada package, prepares each NixOS host and switches it under a supervisor that
survives Vada. It is this project's helper, and the engine knows nothing about it. It carries out authorized requests
and answers with what it observed. It does not choose a version, publish source or a pin, or judge a Design.

The [delivery guide](../../.vada/delivery.md) gives the rollout order and checks. The journeys below use
disposable hosts. Before a live switch, review [host setup](../../.vada/helpers/fleet/site.md) and
the [limits of the evidence](#what-is-missing-for-a-live-switch).

## Using it

Each command prints one JSON object with an `outcome` and, where it helps, a `reason`. Requests are JSON on standard
input. An unknown field is an error.

```sh
vada-fleet --host vermissian package < package.json
vada-fleet --host vermissian on ultraviolet prepare < prepare.json
vada-fleet --host vermissian on ultraviolet switch < operation.json
vada-fleet --host vermissian on ultraviolet status v0.97.0-ultraviolet
```

| Exit | Meaning | Outcomes |
|---|---|---|
| 0 | Go on | `ready`, `installed`, `healthy`, `armed`, `clear` and the like |
| 75 | Wait, then ask again | `running`, `pending`, `offline` |
| 3 | Stop | `refused`, `stopped`, `failed`, `unknown`, `uncertain`, `restored`, `restoration-…`, `at-risk`, `notified` |
| 1 | The helper itself failed | `error` |

`--host` is the host that the command runs on. `on HOST` runs it there through the host's `reach` command.
`offline` says only that the host was not reached. For `switch` it does not say that the switch was not accepted: the
connection may have been lost after the receipt was stored and the supervisor started. The helper therefore reads the
operation's `status` until its deadline. The adapter waits for the operation and incident it asked for. On recovery
it also waits for the decision ID. An earlier receipt or an absent operation cannot settle a lost reply. If the
deadline passes first, exit 75 keeps the resource claims until the writer is known to have stopped.

After 0 or 3 the operation's writes have ended. While a supervisor may still write, or the answer is unknown, the
command exits 75. A repeated `switch` for an operation that the host cannot answer is sent again, and the host finds or
stores it with the same request.

| Command | Request | What it does |
|---|---|---|
| `package` | `configRef`, `revision` | Builds the package at most once, checks its embedded revision, pushes it to Attic and compares the hash there |
| `prepare` | `configRef`, `package`, `expect`, `accept` | Fetches that package, realizes this host's own system, keeps both systems and compares them. Activates nothing |
| `switch` | [An operation](#an-operation) | Records it and starts its supervisor |
| `status ID` | | The receipt, whether a supervisor runs, and what the host runs now |
| `recover ID` | Nothing, or [a decision](#recovery) | Continues an operation whose supervisor is gone, or carries out one decision |
| `exposure` | `configRef`, `package` | Names the hosts where an ordinary switch would install a stopped package |
| `hold ID`, `unhold ID` | | Stops every later write on this host, also a restoration |
| `watch-arm` | `id`, `incident`, `host`, `operation`, `deadline` | Tests the owner's independent route, then watches another host |
| `watch-inbox ID` | `incident` | Returns the watch's receipt, defers during delivery, or records that the controller owns the page for this incident |
| `watch-status`, `watch-disarm`, `watch-reconcile` | | See [the watch](#the-independent-watch) |
| `observe` | | The profile, the running system, and the package behind each service process with its revision |
| `cached` | `path`, `revision`, `narHash` | Whether the cache holds this package. Builds and pushes nothing |
| `unpin ID` | | Lets the garbage collector have the systems of a settled operation |

`configRef` is a flake reference at a full commit. The package comes from the *configuration's* attribute, because
`nix-config` gives Vada its own nixpkgs and Vada's flake output is therefore another store path.

`prepare` answers `pending` while the cache lacks the package, and never builds it. It answers `stopped` for another hash,
another package or a change that the host's `expect` list does not name. The answer has the full diff. Somebody who
finds the change acceptable sends its `diff.digest` as `accept`. A repeated `prepare` reuses what is still there.

## An operation

```json
{
  "id": "v0.97.0-ultraviolet",
  "rollout": "v0.97.0",
  "incident": "release-1f0c/ultraviolet",
  "host": "ultraviolet",
  "package": {"path": "/nix/store/…-vada-0.0.0", "revision": "…", "narHash": "sha256-…"},
  "previous": "/nix/store/…-nixos-system-ultraviolet-…",
  "desired": "/nix/store/…-nixos-system-ultraviolet-…",
  "diff": "sha256:…",
  "deadline": 1798200600000,
  "permit": {"id": "list/grant-7", "expires": 1798200300000},
  "after": [{"host": "vermissian", "operation": "v0.97.0-vermissian"}],
  "watch": {"host": "vermissian", "id": "v0.97.0-watch"},
  "restore": {
    "permit": {"id": "list/rollback-2", "expires": 1798204200000},
    "from": "/nix/store/…desired…", "to": "/nix/store/…previous…",
    "storage": ["c431a3a5…"], "seconds": 600
  }
}
```

`package`, `previous`, `desired` and `diff` are copied from `prepare`. Times are Unix milliseconds. The ID stands for
exactly this request: the same request finds its receipt, and another one is refused. The one exception is an operation
that was refused and wrote nothing (`activations` is 0). The same ID may then be accepted again with a fresh `permit`,
`deadline`, `incident` or `watch`. Any other change is still refused.

Each host has its own operation. `rollout` is the same text in all operations of one Release, and `after` names the ones
that must come first.

The supervisor takes the host's activation lock and checks all of the following. Then it saves its intent, checks them
**again** and writes. The start limit, the permit and the holds are read last, directly before the write begins, after
the intent is saved. A refusal there writes nothing.

- The deadline and the permit have not passed, and no hold is in place.
- The configured `authority` command answers yes now.
- Each operation in `after` is healthy for the same rollout and package, and its host still runs it.
- The watch is armed and running for this operation. A controller's switch without a watch needs `supervised` with
  the owner's decision to attend it.
- No other operation on this host is unsettled.
- The host has the expected profile and running system.

Baseline probes run after the first of these checks and before the intent. The supervisor waits for one that is still
`unknown` until the deadline. If one fails, or does not pass by then, or the host has none, nothing is written.

### What the receipt says

| Outcome | Meaning |
|---|---|
| `healthy` | Every service process runs the package, every probe passed in time, and the processes were still the same afterwards |
| `failed` | The host was observed to be wrong: a probe contradicted, or a process was missing or stale at the deadline |
| `unknown` | Evidence was missing at the deadline |
| `uncertain` | The switch stopped halfway. Nothing else runs on this host until it is recovered |
| `refused` | Nothing was written |
| `restored` | The previous system is back and healthy. `switch` keeps the failure |

`switch.published` says that the host was observed to have the system, separately from `switch.health`. `activations`
counts writes. `earlier` has each result that a decision replaced, so a later success does not hide a failure.
`reconciled` means that the reply was lost and the host itself settled the question. No restart moves a deadline.
A `resume` that is refused keeps the `failed` or `uncertain` outcome it replaced, so recovery stays open. Its reason is
listed in `refusals`.
`running` with `switch.asked` and no `switch.baseline` means that the baseline is still pending.

**Restoration is automatic only when this host observed a failure itself**, and only with a `restore` permit for exactly
these two systems. The failed system must still be in place, and the store must have a schema named in `storage`.
`unknown` never restores, so a partition cannot. An activation that complains while Vada works is `failed` and
restores nothing.

## Recovery

The record on the host is enough. This works from any host while the controller is down:

```sh
vada-fleet --host vermissian on ultraviolet recover v0.97.0-ultraviolet < /dev/null
```

It starts a supervisor again if the operation has no outcome yet. An activation that completed is verified and not
repeated. After a reboot this command is needed, since systemd forgets the supervisor's unit.

A settled operation takes a decision, which is carried out once per `id`:

| `action` | Also needs | Effect |
|---|---|---|
| `verify` | `deadline` | Looks again. Never writes, and never leads to an automatic restoration |
| `resume` | `deadline`, `permit` | Finishes a failed or half done switch |
| `restore` | `restore`, as in an operation | Goes back to the previous system |
| `settle` | `deadline` | Decides an `uncertain` switch from a reading of the host, and writes nothing. If the host runs the new system with its profile, the switch is confirmed and the probes decide in a new window. If it runs the previous system with its profile, the switch is `refused`. A healthy third system with a matching profile settles as `failed` without publication credit. An inconsistent host stays uncertain |

A recovery decision does not ask the `authority` command, because that may be part of what failed. Its permit, a hold and
root access to the host are the limits.

## The independent watch

Run `watch-arm` on another host before a controller's switch. It sends a test through `receiver` and refuses to arm
unless the receiver confirms it. Give it a later deadline than the operation, so that a host that can answer has settled.

| State | Meaning |
|---|---|
| `disarmed` | The switch was healthy or refused. Nobody was paged |
| `notified` | The owner was told once, with the last confirmed state and the recovery command |
| `transferred` | Vada owns the page, its inbox already had the incident, or `watch-disarm` handed it over |
| `reconciled` | The host was read again. `final` has its outcome |

After a settled outcome of a host that answered, the watch keeps asking the inbox for `graceMillis` of `fleet.json`, two
minutes by default, before it pages the owner. A silent host is still reported at the deadline.

The watch can only read. Silence is reported as `unknown`. Each look, and each ask of the inbox, is bounded to one minute,
so a host that never answers cannot keep the deadline alert from being tried. Before the final inbox check and each send
the watch persists `sending`. The receiver has one minute to answer. A rejection or missing receipt ends that attempt.
The watch gives the inbox another grace period and checks it again before every retry under the same incident ID.
If the inbox has taken the incident, the watch transfers it. If the inbox is down, independent delivery continues.
After recovery call `watch-reconcile`. `notification` has the `id`, `delivered` and `receipt`. The inbox records the
incident under that ID, quietly when `delivered` is true.

## Commands that the project supplies

[`fleet.json`](../../.vada/helpers/fleet/fleet.json) supplies the inventory and base commands.
[`vada-site render`](../../.vada/helpers/fleet/vada-site) adds the host authority check, continuity
probes and independent receiver. The helper uses commands from the installed configuration as argv lists.
A request cannot add one.

| Setting | Contract |
|---|---|
| `authority` | Gets the whole operation on standard input. Exit 0 permits its switch now. Without this command, no switch runs |
| `probes` | Each has a `name`, `argv`, `seconds` and `baseline`. See [the probe handoff](#the-probe-handoff) |
| `receiver` | Gets `{"id", "kind": "test" or "alert", "host", "operation", "outcome", "text", "confirmed", "recovery"}` on standard input. Answers `{"id", "receipt"}` with the same ID, and delivers one ID once |
| `inbox` | Gets an incident key. Exit 0 means that Vada has raised it |
| `storage` | Prints the identity of the store's schema. Here it is the digest that `OpenController` requires |
| `launch` | Starts a process outside the caller. `{unit}` becomes its name |
| `reach` | Prefix that runs a command on the host as root. Exit 255 means not reached |

Output is redacted and shortened in the receipt. Do not print credentials.

### The probe handoff

A probe exercises behavior through access that belongs to the owner. So the supervisor runs it, never the controller or
a process below it. `launch` hands the work to a service that the owner provisioned, which is systemd here. The probe
learns only this from standard input:

```json
{
  "phase": "health", "operation": "v0.97.0-ultraviolet", "host": "ultraviolet",
  "package": "/nix/store/…-vada-0.0.0", "revision": "…",
  "window": 0, "since": 1798200310000, "deadline": 1798200600000,
  "rollout": "v0.97.0",
  "after": [{
    "host": "vermissian", "operation": "v0.97.0-vermissian",
    "outcome": "healthy", "settled": 1798200120000, "seen": 1798200300000
  }]
}
```

It exits with 0 and prints the verdict, also when the verdict is `failed` or `unknown`:

```json
{
  "phase": "health", "operation": "v0.97.0-ultraviolet", "host": "ultraviolet",
  "package": "/nix/store/…-vada-0.0.0", "revision": "…", "window": 0, "deadline": 1798200600000,
  "outcome": "passed", "detail": "Recovered the receipt of a fresh command", "observed": 1798200342000
}
```

All times are Unix **milliseconds**. `package` and `revision` name the version that the phase is about, which is not
always the one that runs:

| `phase` | When | `package` and `revision` | Runs meanwhile | `since` |
|---|---|---|---|---|
| `baseline` | Before the write, on every host | The new version | The earlier version | When the baseline began |
| `health` | After the switch was confirmed, until the deadline | The new version | The new version | When the switch was confirmed |
| `restored` | After a restoration was confirmed | The earlier version | The earlier version | When it was confirmed |

- `passed` is evidence. `failed` is a contradiction and ends the wait. `unknown` is asked again until the deadline. This
  is the same in all three phases.
- A verdict counts only if it repeats the phase, operation, host, package, revision, `window` and deadline of the
  question, and was observed between `since` and `deadline`. **Any other verdict is missing evidence**, whatever it says.
  So is another exit code or no answer.
- **`window` tells a new look from a repeated question.** It belongs to one rollout, host, operation and phase. It is 0
  until somebody decides about the operation. Each fresh decision advances beyond the last window used for
  the switch or its restoration, including windows spent retrying a refusal. Two windows can have the same `since` and `deadline`.
  A verdict without a `window` is for window 0. A window permits nothing. A retry of a refused operation under the same
  identity asks the next window.
- Within one window the question never changes, not by one byte. The supervisor saves it before it asks, and repeats it
  after an `unknown`, a lost answer, a restart or a repeated decision. So a probe can begin its command once and find it
  again, and can refuse a different question for a window that it knows.
- In `baseline`, `after` stays as it was at the first question. The supervisor still reads the canary, the authority, the
  holds and the host again after the baseline has passed, and the write needs all of them.
- `baseline` can be asked again after a restart, but never once the write has begun. A resumed switch asks none. A
  restoration has its own deadline.
- The baseline and the health check share the operation's deadline. A slow baseline leaves less time for the other.
- The receipt keeps each `outcome`, `detail` and `observed` time in `switch.baseline` and `switch.checks`.

**What the controller's probe can rely on.** Its `baseline` comes after the canary was found healthy and before anything
on the controller is replaced, so this is the moment to snapshot sessions. The probe keeps the snapshot itself, by
operation, where a switch does not remove it. `after` is what this host's supervisor read from the other host when it
last authorized the write, not a claim of the controller. It is always `healthy` and for the same rollout, package and
revision, and is absent when the operation has no `after`. A probe that needs it and does not get it answers `unknown`.
The whole receipt of the canary, with its verdicts and earlier failures, comes from
`vada-fleet --host ultraviolet on vermissian status v0.97.0-vermissian`, which only reads.

**Binding a probe.** Each host's entry in `fleet.json` lists its own:

```json
"probes": [{"name": "continuity", "argv": ["/nix/store/…-probe/bin/probe", "…"], "seconds": 120, "baseline": true}]
```

- `argv` runs as root without a shell and with the environment of the supervisor's unit. Name the program by an absolute
  path that is fixed before the rollout, not by one from the package that it judges. Change user in `argv` if needed.
- One run may take `seconds`, or 60 without it, and then counts as `unknown`. Leave time for more than one run before
  the deadline.
- `baseline` makes the probe run in all phases. Without it the probe skips `baseline`. A host needs at least one
  baseline probe, or its switch is refused.

## Binding it to a Release

A Shipper proposes [guarded operations](guarded-operations.md). `.vada/helpers/fleet/vada-rollout` turns one into an
operation of this helper. It reads the `VADA_*` variables, and `VADA_START_BY` becomes the end of the permit.

| Command | Changes, exactly | What it does |
|---|---|---|
| `distribute CONFIG` | `cache:vada`, from `absent` to the accepted revision | `package`, and keeps its answer for the switches |
| `switch ROLLOUT CONFIG [--after HOST]… [--watch HOST]` | `service:HOST`, from the revision that runs to the accepted one | `prepare`, arms the watch if one is named, `switch`, and waits for the supervisor |
| `restore ROLLOUT SCHEMA…` | `service:HOST`, back | `recover` with a `restore`. Its action is `restore`, which no other permission covers |
| `read host HOST`, `read cache CONFIG` | Nothing | The revision that the host's processes run, or that the cache holds for a configuration |
| `healthy ROLLOUT HOST [--adopt CONFIG [--after HOST]…]` | Nothing | `healthy` or `restored` if both the supervisor and the recorded probe verdict say so |
| `told HOST...` | Nothing | `told` if a watching host's receipt says that the incident's alert was delivered. See the notes below |

- `distribute` sends its `permit` with `package`. A push begins only while that permit holds, so a long build cannot push
  late. A package that is already cached needs no push.
- `CONFIG` is a `configRef`, and `ROLLOUT` a name that the Shipper chooses. One rollout switches a host once. A new attempt
  after a failure needs another name, because the probe begins a new comparison with it. An attempt that stopped before
  the host was asked, such as by an expired permit or a refused watch, leaves the name to another operation. The same
  operation may still be given again.
- **A host can run the accepted package before its turn**, for example after an ordinary switch. `healthy … --adopt CONFIG`
  has its supervisor examine what runs, with the baseline and every probe, and a later `--after` accepts that evidence.
  The operation names one system as the earlier and the desired one, so it can write nothing and needs no watch. The
  `authority` command is asked as for a switch. A host that runs the package in another system than `CONFIG`
  gives stays unknown, and so does one without the package that `distribute` recorded. Plan every `healthy` of a switch
  with `--adopt`: once the rollout has switched the host itself, it changes nothing.
- `vada-rollout` uses the exit codes [above](#using-it) in the same way. An error that it did not expect exits 75. The
  engine reads that as unknown, and the writes may continue.
- The operation keeps Vada's identity on the host. A repeated call finds it, and so does a controller that replaced
  itself. `vada-fleet … status operation-…` shows it while the controller is down.
- `healthy` asks for the evidence of exactly this operation and its latest window. An earlier pass, or one of another
  rollout, does not count. It exits 1 only for a contradiction that the helper reported, or a probe that printed
  `verdict fail`. Anything else exits 0 and prints nothing, which the engine reads as unknown. That includes a probe or
  helper that crashed, an unreadable answer, and an activation that complained while the supervisor kept a healthy
  system (`failed` with `switch.health` healthy). The last one restores nothing.
- The probe's pass counts until the deadline of its window. A `healthy` after that decides a `verify` on the host and waits
  for the new look, so a grant that came late does not stop the rollout. An operation that ended without an answer gets a
  new look in the same way, from a minute after its deadline. Such a look can find a failure, which then counts.
  The adapter records the verification decision and deadline under `looks` before asking. A retry of that decision
  keeps the deadline. A lost reply needs the matching decision in status and a pass needs a newer, unexpired window.
  Missing status or decision at the end of the wait is unknown. It allows neither promotion nor restoration.
  If the host never received a decision whose deadline passed, inspect its status and request a fresh `verify`
  on the host to establish a new window.
- After recording an incident, the controller asks `told HOST...` for the receipt under `VADA_INCIDENT`.
  It reads `watch-status` and prints `told` for a matching receipt. An armed watch can start a send at any time.
  Before the inbox can take responsibility, `watch-inbox` checks the incident on the watch host under the same
  lock that protects the start of every send. It returns any delivery that won the race. While a send is in
  progress the adapter answers `pending`, including while the watch saves its receipt. Otherwise the watch host
  saves the handoff before answering. Even after restart, a watch checks that record before sending. A controller
  that crashes after takeover owes the page from its durable incident on recovery. Only notification records change.
- Upgrade the watch and adapter together. Older watches lack this handoff. An operator taking over can use
  `watch-disarm`. If the watch is unreachable or the receipt query times out the controller pages. An incompatible
  watch, partition or lost receipt can leave both routes delivering. To guarantee one page, the shared receiver or
  final device must map the watch and inbox IDs to the same occurrence, durably deduplicate it and return a stable
  receipt. A later occurrence needs its own key.
- `switch` ends when the supervisor has settled. The plan's probe therefore needs no `retrySeconds`. Give the transition a
  `deadlineSeconds` that is longer than `seconds` in the bindings.
- The watch uses the key of the incident that Vada would raise, so the owner hears of a stopped switch once.
  Vada names it in `VADA_INCIDENT`. After an answered stop the next attempt has a new key and a new watch. If the
  host already has the operation, it keeps its first watch, and `told` reads what that one reports from then on.
- Calling a stopped attempt again keeps the deadline it was given, so the watch it armed still matches. Once that deadline
  has passed, the call stops and asks for another rollout name. A retry that answers the stop gets a deadline of its own.
- `--bindings` may be given once. A second one, in either spelling or as an abbreviation, stops the helper, so that a
  proposal cannot replace the approved bindings.
- A controller's switch without a watch needs `--supervised WHO`, which is the owner's decision. WHO must be named in the
  bindings' `supervised` list, which the owner writes. An argument that the Shipper can write cannot grant it, so any
  other WHO stops the switch, and so does a `--supervised` when the list is empty.
- A diff with other changes than expected stops. `--accept DIGEST` goes on after somebody has read it.

For a [standing installation](../../.vada/helpers/fleet/site.md), the Shipper can call the supervisor
directly. Select the builder, canary and watch from online workstations and retain the package receipt
for the unprivileged probes. Earlier guarded installations use the adapter on Ultraviolet with
`/etc/vada-shipping/rollout.json` and a staged plan. The following flags concern that adapter.

When all three are online, Gnomon follows Vermissian and Ultraviolet follows both. If Vermissian was offline
at selection, Gnomon goes first. Name each predecessor with `--after HOST`. For controller replacement,
use `--watch HOST` and attach `told HOST` for that first workstation. The site check refuses a supervised
override. If no workstation can watch, stop for operator approval of a separate procedure.

## Installing it

Build it from an approved revision, never from the Candidate that it ships. The hook option keeps the build out of Attic
until somebody decides to distribute it.

```sh
nix-build --option post-build-hook '' .vada/helpers/fleet
```

Copy the resulting store path to every host and protect it there with a garbage collector root. All hosts must have the
same path, because `on` calls it by that path. Run it as root. Use `libexec/vada-fleet` with
`--config /etc/vada-shipping/fleet.json` for the rendered host configuration. The `bin/vada-fleet`
wrapper uses the base inventory alone.

## What was measured

`TestDeliveryFleet…` in `internal/integration/delivery_fleet_test.go` runs the helper as separate processes on two hosts
that can be killed and cut off. The simulated Nix, Attic, systemd and ssh log every build, fetch and switch.

| Blueprint | Journeys | Established |
|---|---|---|
| `singleton` | Singleton | 1 build, 1 push, 1 fetch, 1 system per host and 1 switch per host, also after every request was repeated |
| `authority` | Authority, QueuedPermit | 0 switches when permission is denied, ends or is held after the intent, or expires in the queue. 1 with permission |
| `distribution` | Distribution | 0 switches for a missing entry, another hash, another package or an unaccepted diff. 1 fetch and 1 system build after a reconnection |
| `canary-recovery` | StaleCanary, RestartAfterEffect, RestartBeforeEffect, PermittedRestoration, RestorationRefused, RecoveryDecision, EarlierFailure, Windows | A stale canary blocks the controller, also after a healthy receipt. A failure stays on record after a later look passes. A lost result is recovered with 1 switch. A half done one waits for a decision. Each decision gets a new look, also at a restored host and with an unchanged deadline. A repeated decision or a restart gets none |
| `published-pin` | PublishedPin | The controller is at risk, also while unreachable, until the configuration goes back |
| `promotion` | Promotion, BaselineRestart, BaselineRecheck, Handoff, DeadlineSurvives, ProbeOwner | Only the healthy cases promote. A baseline that is pending first and passes later gives 1 switch. One that fails later or stays pending until the deadline gives 0. Supervisors that were lost during the baseline, or with its answer, are replaced by one that asks exactly the same. 0 switches when a hold, the end of the grant, a changed canary or a changed host comes while the baseline is pending. The baseline replay uses a verdict for another phase. `TestVerdictMustAnswerTheQuestion` checks operation, revision, window and time separately. A canary of another rollout or package and a host without probes stop the switch. The controller's baseline runs after the canary is healthy and before the write, and learns which canary it was. A restart keeps the deadline. Probes run below the provisioned service, also when the controller that asked was killed. Below the controller they establish nothing |
| `outage` | Outage, Partition, WatchRequired | 1 test and 1 alert for one incident. A partition with a valid restore permit restores nothing |

The simulated probe keeps the first question of each window. It refuses another one and repeats what it decided.

`TestRollout…` in `delivery_rollout_test.go` runs this helper with the real probe, real `vadad`, `vada node` and session
processes, and a Shipper that uses only its public tools:

- **ReplacesItsController.** One build goes to both hosts. The canary's baseline is pending while it does not answer, its
  supervisor is lost, and the next one goes on with the same question and one command. The controller replaces itself
  through its own Release. Two sessions from before end once. A new look passes, its repetition changes nothing, and
  after a session is lost the next look fails although remote commands work. Vada then raises an incident.
- **RestoresItsCanary.** The new canary cannot work. The controller stays, and nothing goes back before a separate permit.
  The restored canary has to do what failed. When it breaks again, a new look says so and the first verdict stays.
- **AdapterRefusals.** An ended permit, another resource, an undistributed package, another running version, a missing
  predecessor or watch, and a used rollout write nothing. A repeated operation switches once.

Before the helper existed, every journey failed. Later, single guards were removed one at a time to see a journey fail.

**The journeys cannot reach a live system.** Their processes get no login, home directory or Nix settings of the
developer, and a Nix daemon address that leads nowhere. Programs such as `nix`, `attic`, `ssh` and `sudo` are replaced
by ones that record the call and fail the journey, which `TestDeliveryFleetIsolation` shows. All of them also passed once
with the real daemon's socket hidden and without a network.

`TestDeliveryFleetOnlineSite` in `internal/integration/delivery_site_test.go` runs the real site helper with
a supplied audience. It checks the exact order, canary and predecessors with all three online and with
Vermissian excluded. Each controller request passes before separate refusals for a missing watch and a
wrong package revision. This tests planning and host authority only. It never discovers or switches hosts.

## What is missing for a live switch

- **Host approval.** Verify the installed files and staged plan. Rendering supplies probe phases for each host.
  The plan lists any additional workstation in `canaries` with its predecessor. See [the probes](vada-probes.md).
- **Notification.** The receiver writes a durable message to the watch host's independent inbox. Its receipt
  establishes local storage only. Check the watch record and inbox even during a controller outage.
- **Recovery.** Vermissian and Gnomon have no `storage` command for helper restoration. Restoration requires
  separate authority.
- **Access.** The helper runs as root and reaches other hosts as `joshsymonds`. Whether that user's ssh key works there
  without a login session was not tested. `on HOST observe` shows it. The same is true of `attic push`.
- **Who is the owner.** The supervisor is only as separate as the host makes it. On these hosts the controller's user may
  use `sudo` without a password, so a process below the controller could start a supervisor itself or change its records.
- **An unintended upload.** The first build of this helper ran without the hook option. Vermissian's build hook
  uploaded one store path to the household Attic cache. Its store path hash is `bpyd235xlngmb66sf3s0qvr4gl1a31dp`.
  That build contains the helper and inventory and no credentials. It is not an approved version. Do not install it.
- **Historical checks.** On Vermissian, `observe`, `package` and `prepare` ran against the live Nix, Attic and v0.96.0
  configuration with a temporary state directory. They found everything in place and built nothing. Ultraviolet's
  processes and schema digest were read by hand with the configured commands. That exercise did not test
  `dry-activate`, `systemd-run`, switching, Attic push or fetch. It predates the Vada service and state paths.
- **What the diff shows.** `nix store diff-closures` misses a change that alters neither a version nor a size.
  The changed units come from `dry-activate`, which does not see units of the user's manager.
- **An activation can hang.** Nothing ends it. The watch reports it at its deadline.
- **A broken baseline cannot be overridden.** Repair it or switch by hand.

## Coordinated protocol and schema change

**Hold publication until the installed route is proven.** Protocol 9 changes the service names,
RPC paths, store identity and clients together. The [standing pair](../../.vada/helpers/fleet/joint.md)
is a rehearsal build. Its Vada endpoints cannot capture or recover a running v0.107.0 fleet.

### Moving from v0.107.0 to protocol 9

1. Rehearse the complete selected inventory with a coordinator and independent observer outside the
   services being replaced. Require a matching v8 observer for the source and a v9 observer for the
   destination. Exercise the loss of either controller and recover the same receipts. Require actual
   installed routes, a tested restore and separate authorization for any desktop replacement.
2. Record the [host inventory](../../scripts/migration/host/README.md#before-fencing), controller
   image and locator, working clients, release pins, backup locations and exact service generations.
   Let switching sessions finish naturally. Never move the files of a live controller session.
   Confirm the work queue is settled. Fence new work, restarts and all writers across the fleet.
3. Follow the [offline host sequence](../../scripts/migration/host/README.md#offline-sequence) and
   [stage tmux options](../../scripts/migration/host/README.md#tmux-state) before creating the new store.
   On the controller use the [offline importer](../../internal/store/postgres/README.md#one-time-offline-import-from-v01070).
   Compare the whole image on the selected socket with writes disabled. Verify every host's receipt,
   thread identities, prompt IDs, cursors and provider history. Preserve the unmodified source.
4. Before the first seal and with writes still fenced, a failed check requires returning tmux metadata
   and host state, verifying the original locator and database, then restoring the matching fleet.
   Once any seal or possible write occurs, keep evidence and recover forward. Never serve a stale copy.
   Seal each verified host, retire staged source options and enable the verified Vada generation.
5. Verify registration on every selected host, paired command retrieval, sessions, provider resume,
   new MCP tools and a fresh backup and restore. Replace clients against the new endpoints. The Android
   package ID changed, so verify settings, notifications and access on the new install before retiring
   its predecessor. [Import each closed desktop workspace](../../scripts/migration/desktop/README.md)
   before first launch. Check drafts before retiring old profiles. Complete host
   cleanup only after all old processes have exited. Record outstanding destinations separately.

### Historical v7 to v8 procedure

The following procedure covers the v7 to v8
protocol change. It does not establish continuity across a change of service names, sockets or state paths.
The ordinary canary exchanges work with the previous controller. It cannot promote a v8 node against v7.
The [standing pair](../../.vada/helpers/fleet/joint.md) coordinates selected node services with Ultraviolet.
Vermissian remains the independent watch.
Include any other selected node between Vermissian and Ultraviolet, with the same verified installation,
guard and recovery prerequisites. This does not select additional destinations or replace a desktop.
Verify the exact approved audience, accepted assembly, permits, holds, installed helpers and independent
recovery with the Director before publication. No member may be silently omitted.

Native Shipper distributes and prepares the accepted package and all selected systems as usual. Preserve the previous
systems, package, durable work, socket and controller data. Arm the independent watch on Vermissian for the
Ultraviolet operation and incident with a deadline later than the switch. Supply one ordinary operation
per service host as a JSON array, watch host first and controller last. Use identical rollout and package fields, distinct prepared
systems, and live permits covering the copy, checks and any authorized return. Omit empty optional fields.
The controller names every node operation in array order in `after` and the armed `watch`.
Node operations omit `after`. Do not include `restore` or
`supervised`. Only the installed joint policy may authorize the fenced return. The ordinary restoration
rules remain in force for ordinary operations.

On an authorized release, the entry point is `/etc/vada-shipping/vada-joint submit` on Ultraviolet as the
project user, with that array on stdin. It freezes the request under
`~/.local/state/vada-shipping/joint/SHA256(rollout)` and starts a separate user service. The same key names
`vada-joint-KEY.service`. After a lost answer read this unit, directory, each host's `joint-status ID`,
ordinary `status ID`, `observe`, watch status and independent inbox. A ready joint-status reports the last
durable phase only. A watch alert on a known joint receipt points to this command. When identity is
uncertain, inspect status and the coordinator journal first. Ordinary `recover` rejects joint receipts.
Do not submit again or substitute a directory.

1. [The executor](../../scripts/delivery/probes/joint.py) reserves each prepared system and proves the v7
   exchange before stopping services. Persistent unit conditions prevent automatic starts. Holders and spools
   stay in place. The host receipts exclude ordinary switches. The controller requires every prepared
   peer and checks each live profile and phase before each transition. On reserve or snapshot failure
   before `fencing`, the executor cancels the nodes then the controller. Each must confirm cancellation or
   absence before the coordinator records the array in `cancelled`. The watch requires that proof to disarm
   on controller cancellation. A missing controller receipt still needs investigation at the watch deadline.
   The independent service restarts on failure, including ordinary errors. It can retry cancellation from
   `reserving` only before fence intent. After fence intent without proof of stop, preserve exclusion
   and escalate for inspection. Before each host stop or start the executor refreshes all selected hosts' permits,
   holds and watch. The local guard repeats the check before stopping and before releasing each unit.
2. [The copy](../../internal/store/postgres/cutover.py) requires a stopped source, compares every copied table
   and binds the new image to its identity. After copying, check every fence and refresh all selected hosts'
   authority and the watch before activating each system. The temporary postmaster
   denies the writer on the actual socket. The executor proves this rejection and compares the complete serving
   image including the new tables, then rechecks the watch, authorizations, identities and fences.
3. Before `writes-possible`, failure or process replacement may hand back under the original permits only with
   uninterrupted fences, a clean unchanged source and known host state. It stops its own staged postmaster,
   restores the two pinned systems in reverse order and checks the original store on startup.
   If the independent service died and took its temporary postmaster with it, require the same
   staged directory and cluster, intact writer fence, clean shutdown, and no PID, socket or socket lock. Both
   `reverted` receipts retain exclusion through restart. Only after both starts may `joint-return` verify
   the prior package, profile and system, first on the node and then on the watched controller. Check
   the `returned` record, original service executables and watch alert. The paired `reverted` record lets
   recovery resume a partial restart without repeating database handback. A missing unit fence requires
   its matching durable release intent. Each restart rechecks authority, active units and the serving store.
   Missing proof stops recovery.
4. **From the durable writes-possible marker onward, repair forward only**, even on a lost enable answer.
   Commit both supervisors before releasing services. [Serving](../../internal/store/postgres/serving.py)
   atomically exchanges the fixed pgdata path for a symlink to the verified copy. Preserve
   `pgdata.before-SYSTEM` and the complete operation directory. Its `copy/pgdata` is now permanent storage.
   The normal PostgreSQL service must show the same image again before releasing the controller.
   Before selection begins, a replacement executor checks both unit fences, permits and watch.
   It requires the original stopped source and the recorded temporary cluster. After a clean loss
   as above it restarts only that cluster with the writer rejection in force. It verifies the live
   rejection and complete image again and refreshes both hosts' checks before continuing the commit.
   With `selected` matching `verified` and no `started`, replacement can finish the guarded service start
   and paired probes. Ambiguous selection, changed data or an interrupted probe requires forward inspection.
   Never manually replay enable or remove a marker to retry.
5. [Paired probes](../../scripts/delivery/probes/coordinated.py) require the new revision, v8 registration, a
   fresh remote execution and retrieval, both original receipts, Releases, sessions and work. The independent
   service follows the original results. Both receipts must finish healthy, the watch disarm and `finished`
   exist. Reconcile partial results and incidents with the Director. No timeout authorizes another write.
