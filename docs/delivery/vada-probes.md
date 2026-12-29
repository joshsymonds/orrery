# Probes for a Vada rollout

`scripts/delivery/probes/vada-probe` answers one question at each step of a [Vada rollout](project-publishers.md#deciding-whether-to-promote-vada):
do the observed facts support the next step? It belongs to this project. The engine knows nothing of its criteria. It
switches, restores, publishes and alerts nothing. The fleet activation and its supervisor do that, and read its verdict.

It needs Python 3, `psql`, `git` and Linux. The store and `/proc` stay readable while the controller is down.

**Run it as the owner, on the controller's host.** It submits a command and reads Designs, which the controller allows
only its owner. It refuses a session and any process that the controller started, and the probe then exits 2 at once. A
supervisor that runs the probe must therefore be started by the owner or by a service of its own, never by `vadad` or a
delivery role. What a policy runs [reads the recorded verdict](#under-a-shipping-policy) instead.

```sh
vada-probe PHASE --plan PLAN --record RECORD [--host CANARY] [--attempt NAME] [--deadline UNIX]
vada-probe PHASE --plan PLAN --record RECORD --check [--operation ID --rollout ID [--window N]]
vada-probe supervise --plan PLAN --record RECORD <REQUEST
```

`RECORD` is a file for one plan, or an existing directory in which each plan gets a record of its own, named by the
plan's content. The [fleet supervisor](#under-the-fleet-supervisor) uses the second form.
A plan that names further canaries needs the directory, since each canary has a record of its own. See
[further canaries](#further-canaries).

## Phases

Each phase is refused until the latest attempt of the one before it passed.

| Phase | Run it | A pass establishes |
|---|---|---|
| `baseline` | Before any switch | The intended package is on each host. The controller runs and hears the canary. A remote command works with the software that is there now. |
| `canary` | After the canary's switch | The canary's process runs the package, by its program in `/proc`, before and after a fresh remote command. The unchanged old controller has registered that build and got the receipt. |
| `snapshot` | Immediately before the controller's switch | The same canary process and the same old controller still run. The live sessions, commands without a receipt, open Releases and store identity are on record. |
| `controller` | After the controller's switch | Every service of the controller's host runs the package. The new controller reads the same store and Releases, runs a fresh remote command and returns the earlier receipts unchanged. No live session or command was lost. |
| `results` | Once the outstanding work should have ended | Every result that was outstanding at the snapshot arrived once. |
| `canary-restored` | After the canary was restored | The canary runs what `baseline` saw there, is registered with it and runs a fresh remote command. |
| `controller-restored` | After the controller was restored | The controller's services run what `snapshot` saw there. Everything that `controller` checks holds. |

The two restored phases rest on `baseline` and `snapshot`. They also look again at every claim that failed after the
switch. A restoration that leaves the original failure in place does not pass.

The fresh command runs in a disposable repository beside the record. It compares the commit, an edited file, an untracked
file and an annotated tag with the originals, and the machine's name with the canary's. A random value in its output
shows that reading the receipt again did not run it again.

`controller` passes with work still running, and lists it as `outstanding`. A long turn does not hold up a rollout. Use
`results` to follow it to its end.

## Further canaries

A plan may name more canaries than its own, in `canaries`, each keyed by its host. Every further canary is a host of the
plan other than the controller and the canary, and `after` lists the hosts whose passes it waits for:

```json
"canaries": {"gnomon": {"after": ["vermissian", "ultraviolet"]}}
```

Each canary has a record of its own in the record directory. It is a view of the plan with that host as its canary, and its
file is named by the hash of that view. `--host` selects the canary whose record a phase reads and writes, and the plan's own
canary by default. Only `baseline`, `canary` and `canary-restored` apply to a further canary. The controller's phases
(`snapshot`, `controller`, `results` and `controller-restored`) belong to the plan's canary.

The `baseline` of a further canary also claims `after HOST` for each host it names. The claim passes only while that host's
record holds a passed `canary` phase, or for the controller a passed `controller` phase, still before its deadline. Until
then it is unknown, and so is the whole phase: a missing pass never counts as a pass. The later phases rest on that
baseline, so a pass that ages after the switch makes neither the switch nor a restoration unknown.

`--check` with `--operation` and `--rollout` searches the records of every canary for the one window asked for, which is
why the [rollout helper](#under-the-fleet-supervisor) reads a further canary with the same command as the plan's own. Without
a window, `--check` reads the record of `--host`.

## Verdicts

| Verdict | Exit status | Meaning |
|---|---|---|
| `pass` | 0 | Every claim holds, established before the deadline |
| `fail` | 1 | A claim is contradicted, such as a stale process or a lost session. The probe stops at once. |
| `unknown` | 3 | The deadline passed first. **This is no evidence for restoring.** A partition or a stopped controller looks like this. |
| Refused | 2 | The request is wrong, out of order or not the owner's. It establishes nothing. |

The last line of output is a JSON report with `operation`, `phase`, `attempt`, `verdict`, `deadline`, `looks` and
`claims`. A claim has a `name`, an `outcome`, a `detail` and its evidence. The record keeps the same for every attempt.

A deadline is saved before the first look and never moves, whatever a later call asks for. A probe that is started
again continues its attempt, finds the command it already sent and looks at every other fact again. A failed or expired
attempt stays as it is. `--attempt NAME` verifies again with a new deadline and keeps the earlier attempts. Looks are
repeated every `retrySeconds`, 2 unless the plan says otherwise.

## Under the fleet supervisor

The independent supervisor of each host runs one configured command, writes a request to its standard input and reads a
verdict from its standard output. Both commands run on the controller's host, where the plan, the record, the store and
the controller's socket are.

| Host | Configured argv |
|---|---|
| Controller | `["/path/vada-probe", "supervise", "--plan", "/path/plan.json", "--record", "/path/records"]` |
| Canary | `["ssh", "-o", "BatchMode=yes", "controller", "/path/vada-probe supervise --plan /path/plan.json --record /path/records"]` |

```json
{"phase": "baseline", "operation": "switch-8", "rollout": "rollout-3", "host": "controller",
 "package": "/nix/store/…-vada", "revision": "<full commit>", "window": 0, "since": 1798250000000, "deadline": 1798250300000,
 "after": [{"host": "builder", "operation": "switch-7", "outcome": "healthy", "settled": 1798249900000, "seen": 1798249990000}]}
```

`package` is the real store path of the Vada package, not the system closure. `host` is Vada's name. Times are Unix
milliseconds. `window` is a whole number from 0, and 0 if left out. The answer repeats every field but `rollout`,
`since` and `after`, and adds `outcome`, `detail` and `observed`. The probe needs
`after` only for the controller's `baseline`, and reads neither `settled` nor `seen`.

| Request | On the canary | On the controller |
|---|---|---|
| `baseline` | `baseline` | `snapshot` |
| `health` | `canary` | `controller` |
| `restored` | `canary-restored` | `controller-restored` |

A further canary is supervised like the plan's canary, with its own host in each request and its own record. Its predecessors
come from the plan's `canaries`, not from `after`, which the probe reads only for the controller.

**Outcomes.** `passed`, `failed` and `unknown` all exit 0. A refusal exits 2 with its reason on standard error and prints
no verdict. The supervisor reads it, a broken `ssh` connection or a killed probe as missing. Neither missing nor
`unknown` permits a switch or a restoration.

**Time.** Each call takes one look, so the supervisor repeats an `unknown` until its deadline. `observed` is when that look
began, and every fact in it is at least that recent. The first look waits until `since` if this host's clock is behind.
Clocks that differ by more than a phase's window leave only missing answers.

**Asking again.** The rollout, operation, phase and window identify a request. A supervisor that restarts repeats it with
the same `since` and `deadline`. A decided request returns its original answer with its original `observed`, also after a
lost reply or the deadline. An undecided one continues and finds the command it sent. The same window with another time,
package or revision is refused, whatever became of the canary.

The controller's `baseline` is also bound to its predecessor: the canary's `host`, `operation` and `outcome` in `after`.
Repeat them in every call for that window. A call that leaves them out or changes them is refused, also after an answer.
`settled` and `seen` may change. A decided window does not look at the canary's record again, so its answer stays when the
canary is verified again with another result. To act on that result, ask in another window.

**Another window.** A decision to verify or to resume begins one, with a higher number than the operation used for that
phase before. It may keep both times of the last one. The probe looks at everything afresh, sends a command with an ID of
its own and never answers with an earlier verdict. An earlier window keeps its answer. If it was undecided, it stays
`unknown` and is not looked at again. A window only tells requests apart. It gives no permission to switch or restore.

| Phase | What another window compares with |
|---|---|
| `health`, `restored` | The operation's latest baseline that passed. A later one that did not pass changes nothing. |
| `baseline` | The operation's earlier baseline too. Software other than what ran then fails, and so does work that was lost since. |

The canary initially requires the exact controller process that passed its baseline. After a planned replacement,
a fresh canary window can use the controller process that passed in this rollout with that canary operation in
its snapshot. This lets a later host refresh an expired prerequisite. An unrelated restart still fails the check.

**What a request may name.** `baseline` and `health` must name the package and revision that the plan gives the host, so
`baseline` names the target while the earlier software still runs.
`health` and `restored` need a baseline that passed in the same operation. `restored` must name what that baseline saw
running, not what the switch installed. Its `detail` gives the restored identity first, then each failure after the
switch with its outcome now, then whatever else is wrong.

**From the canary to the controller.** The two operations have different names and share the plan and the rollout. Nothing
is read from the canary's disk. `after` must name one operation of the canary as `healthy`, and the latest canary attempt
in this plan's record, whatever its window, must belong to that operation and rollout. The controller's `baseline` then
asks the canary's kernel for the same process, and the controller for its registration and the original receipts. If the
record holds a failure, the answer is `failed` with that operation and its original time. Any other disagreement gets no
verdict.

**Outstanding work.** `health` on the controller compares every session and command of the snapshot. A lost or repeated
result fails. Work that still runs in its original process passes and is named in `detail`, so a long turn does not hold
up the rollout. The owner then runs `vada-probe results` with the same plan and record until each result has arrived.

What each supervisor's service needs:

- To run as the owner, outside `vadad` and the node, with no `VADA_SESSION` in its environment.
- On the controller's host: `python3`, `psql`, `git`, `systemctl`, `ssh` and, for `hash`, `nix-store` on `PATH`,
  `XDG_RUNTIME_DIR` for user units, and `ssh` access to the canary without a prompt.
- On the canary: `ssh` access to the owner's account on the controller's host without a prompt.
- One plan, written by the owner's side before the canary's `baseline` and unchanged until the last answer. A changed plan
  begins another record, so the evidence so far no longer counts.
- A record directory that survives restarts and that only the owner can write.
- Both packages on their hosts before the canary's `baseline`, which checks them.

## Completion and loss

A restarted controller resumes a session whose process died, with the prompt “Resume working.” Its state then reads
`working` or `done` like that of any other session. The probe therefore compares the holder process and the prompts that
were unanswered at the snapshot.

| Observed after the switch | Reported as |
|---|---|
| The same holder runs and the prompt has no answer | `outstanding` |
| The prompt has one answer, whether or not the holder still runs | `completed` |
| Someone stopped the session | `stopped` |
| The holder left an exit record that the controller has not read | Unknown until it is read |
| The holder is gone without an answer or an exit record, or the session became `lost`, `interrupted` or `failed` | Lost, so the phase fails |
| The prompt was answered twice | Lost, so the phase fails |
| An idle session's holder is gone | `ended`. Nothing was running, and the next message resumes the conversation. |

A command without a receipt must keep its spool or gain a receipt with an exit status. A receipt of a Release must keep
its operation ID and content, and no second receipt may write the same content to the same destination. Receipts are
matched by operation and destination, so one transition with several changes keeps each of its receipts. A Release that
wrote nothing may be withdrawn when its batch ends or is set aside, and that is no loss. A Release that recorded a receipt
and is gone is a loss. A Candidate may change batches or reopen publication for added scope while keeping its receipts.

## The plan

```json
{
  "operation": "vada-v0.97.0",
  "vada": "/run/current-system/sw/bin/vada",
  "socket": "/run/user/1000/vada/vadad.sock",
  "store": "/home/user/.local/state/vada/vada.db",
  "controller": "controller",
  "canary": "builder",
  "deadlineSeconds": 300,
  "hosts": {
    "controller": {
      "package": "/nix/store/…-vada", "revision": "<full commit>", "hash": "sha256:…",
      "services": [{"name": "vadad", "unit": "vadad.service"}, {"name": "node", "unit": "vada-node.service"}]
    },
    "builder": {
      "shell": ["ssh", "-o", "BatchMode=yes", "builder"],
      "package": "/nix/store/…-vada", "revision": "<full commit>",
      "services": [{"name": "node", "unit": "vada-node.service"}]
    }
  }
}
```

- `vada` is the path to the client executable.
- `store` is the base path. The probe reads the connection settings from `<store>.postgres`.
- Host names are Vada's own. List every host that holds sessions, or the holders there read as gone.
- `shell` runs one command string on the host, as `ssh` does. Without it the command runs locally.
- `package` is the real store path, since `/proc` reports real paths. `revision` is what its `share/vada/commit` holds.
- `hash` is optional. It is compared with `nix-store --query --hash` on that host.
- A service is named by `unit`, a systemd user unit, or by `pidFile`. List every service the switch replaces, such as
  `serve` and the gateway.
- One record belongs to one plan. A changed plan starts a new record.

## Under a shipping policy

The controller runs the [health checks](shipping-effects.md#a-destination) of a destination itself, so they cannot run the
probe. `--check` makes no call and looks at nothing. It reads the latest verdict that the owner's run left in the record.

```json
{"name": "canary", "expect": "verdict pass",
 "argv": ["/path/vada-probe", "canary", "--plan", "/path/plan.json", "--record", "/path/record.json", "--check"]}
```

Without more it reads the latest attempt of the phase, whoever asked for it. For a supervised switch, name the one that the
stage needs. `PHASE` is still the probe's name for it, such as `canary` for the canary's `health`:

```sh
vada-probe canary --plan PLAN --record RECORDS --check --operation switch-7 --rollout rollout-3 --window 2
```

`--window` is 0 unless given. If the latest attempt belongs to another operation, rollout or window, the output is empty.
So a pass no longer counts once a later window began.

A failure exits 1 with its reasons. An undecided attempt, a missing record and a pass whose deadline has gone by print
nothing and exit 0, which Shipping reads as unknown. With `retrySeconds` in the policy, Shipping waits for a verdict that
is still being established.

## What it does not establish

- The activation diff, dry activation, the switch and any restoration belong to the activation helper. A verdict about a
  restored system is no permission to restore one.
- A session or command that starts after the snapshot is not compared. Take the snapshot last.
- A planned [cutover](../../internal/store/postgres/README.md#cut-over-to-a-new-schema) changes the store's identity, so
  `controller` fails. That upgrade needs its own plan.
- An idle session's holder that was killed is reported as `ended` and does not fail the phase.
- The gateway and `serve` are identified as processes. Their own endpoints are not exercised.
- It reads tables, holder files and command spools of this revision. The journeys fail when a change moves them.

## Rehearsal

`TestProbe…` in `internal/integration` runs these phases on two disposable hosts with real binaries, the real relay and
separate packages.

```sh
scripts/in-devenv -c "TMPDIR=/var/tmp go test -count=1 -timeout=8m -run TestProbe ./internal/integration"
```

| Journey | Shows |
|---|---|
| `TestProbeSessionContinuity` | Two sessions on different hosts, a Director, a remote command and an open Release survive the switch, and a third session completes during it. Each result arrives once. A stopped controller is unknown. A repeated result, another store and another receipt fail. |
| `TestProbeLostHolder` | A holder dies during a supervised switch. Fresh remote commands pass and the session reads `done`. The phase fails, and so do another window and a new attempt. A holder that dies before a resumed activation fails its `baseline`. The restored controller has the right identity and still fails for the lost session. |
| `TestProbeSupervised` | A stand-in for the fleet's supervisor drives both hosts through their configured commands. Wrong, expired, reordered and session requests and another plan's record get no verdict. A failed canary fails the controller's `baseline`, and another predecessor or rollout gets no verdict, before or after a decision. A call that is refused or answered from the record leaves it unchanged. Another window with the same bounds is answered afresh by a command of its own, for `health`, `restored` and `baseline`, and every earlier answer stays. `--check` reads only the window it names. A restoration passes only with the earlier package and the failed command working. A silent canary stays unknown. Repeated calls send one command and return the original answers. |
| `TestProbePromotion` | A Shipping stage that reads the verdict promotes only the healthy canary. A session cannot run the probe. A wrong hash or revision, an absent package, an unreachable host, a broken baseline, a stale process, a delayed registration, a failed remote command, a silent node and an incompatible protocol do not promote. A probe killed while it waits keeps its deadline. |

These journeys use a stand-in that enforces the supervisor's contract. `TestRollout…` runs the probe under the real
[supervisor](vada-fleet.md#what-was-measured) and a Release. Everywhere both hosts are process trees on one machine,
so they report the same machine name, and `sh` stands in for `ssh`. A run between real machines is still owed before the
first unattended rollout. `just check-changed` runs these journeys when the probe changed.

## Paired v8 and v9 probe

The [coordinated library](../../scripts/delivery/probes/coordinated.py) uses separate records for each selected
worker. It checks a v8 snapshot and retrieves its command before shutdown. After the [serving endpoint check](vada-fleet.md#coordinated-protocol-and-schema-change)
it requires v9 registration, the selected processes and revision, a fresh typed command, and retrieval of both
original results. It compares releases, sessions, holders and outstanding commands with the original snapshot.
The standing executor must run the follow phase independently for outstanding results. A coordinated record
cannot satisfy an ordinary supervised promotion. The current simulation uses Vada endpoints on both
sides. It cannot observe a v0.107.0 controller in place. The [fleet transition](vada-fleet.md#moving-from-v01070-to-protocol-9)
requires separate proof across service names, sockets and state paths.

New command evidence retains the full first terminal CLI response. Replay and retrieval must agree with it.
An older record containing only selected fields cannot establish that comparison. Keep the original evidence
and use a fresh authorized operation for new checks.
