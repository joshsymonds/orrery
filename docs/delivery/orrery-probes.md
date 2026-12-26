# Probes for an Orrery rollout

`scripts/delivery/probes/orrery-probe` answers one question at each step of an [Orrery rollout](project-publishers.md#deciding-whether-to-promote-orrery):
do the observed facts support the next step? It belongs to this project. The engine knows nothing of its criteria. It
switches, restores, publishes and alerts nothing. The fleet activation and its supervisor do that, and read its verdict.

It needs Python 3, `psql`, `git` and Linux. The store and `/proc` stay readable while the controller is down.

**Run it as the owner, on the controller's host.** It submits a command and reads Designs, which the controller allows
only its owner. It refuses a session and any process that the controller started, and the probe then exits 2 at once. A
supervisor that runs the probe must therefore be started by the owner or by a service of its own, never by `orreryd` or a
delivery role. What a policy runs [reads the recorded verdict](#under-a-shipping-policy) instead.

```sh
orrery-probe PHASE --plan PLAN --record RECORD [--attempt NAME] [--deadline UNIX] [--check]
```

## Phases

Each phase is refused until the latest attempt of the one before it passed.

| Phase | Run it | A pass establishes |
|---|---|---|
| `baseline` | Before any switch | The intended package is on each host. The controller runs and hears the canary. A remote command works with the software that is there now. |
| `canary` | After the canary's switch | The canary's process runs the package, by its program in `/proc`, before and after a fresh remote command. The unchanged old controller has registered that build and got the receipt. |
| `snapshot` | Immediately before the controller's switch | The same canary process and the same old controller still run. The live sessions, commands without a receipt, open Releases and store identity are on record. |
| `controller` | After the controller's switch | Every service of the controller's host runs the package. The new controller reads the same store and Releases, runs a fresh remote command and returns the earlier receipts unchanged. No live session or command was lost. |
| `results` | Once the outstanding work should have ended | Every result that was outstanding at the snapshot arrived once. |

The fresh command runs in a disposable repository beside the record. It compares the commit, an edited file, an untracked
file and an annotated tag with the originals, and the machine's name with the canary's. A random value in its output
shows that reading the receipt again did not run it again.

`controller` passes with work still running, and lists it as `outstanding`. A long turn does not hold up a rollout. Use
`results` to follow it to its end.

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
its operation ID and content, and no second receipt may write the same content to the same destination.

## The plan

```json
{
  "operation": "orrery-v0.97.0",
  "orrery": "/run/current-system/sw/bin/orrery",
  "socket": "/run/user/1000/orrery/orreryd.sock",
  "store": "/home/user/.local/state/orrery/orrery.db",
  "controller": "controller",
  "canary": "builder",
  "deadlineSeconds": 300,
  "hosts": {
    "controller": {
      "package": "/nix/store/…-orrery", "revision": "<full commit>", "hash": "sha256:…",
      "services": [{"name": "orreryd", "unit": "orreryd.service"}, {"name": "node", "unit": "orrery-node.service"}]
    },
    "builder": {
      "shell": ["ssh", "-o", "BatchMode=yes", "builder"],
      "package": "/nix/store/…-orrery", "revision": "<full commit>",
      "services": [{"name": "node", "unit": "orrery-node.service"}]
    }
  }
}
```

- Host names are Orrery's own. List every host that holds sessions, or the holders there read as gone.
- `shell` runs one command string on the host, as `ssh` does. Without it the command runs locally.
- `package` is the real store path, since `/proc` reports real paths. `revision` is what its `share/orrery/commit` holds.
- `hash` is optional. It is compared with `nix-store --query --hash` on that host.
- A service is named by `unit`, a systemd user unit, or by `pidFile`. List every service the switch replaces, such as
  `serve` and the gateway.
- One record belongs to one plan. A changed plan starts a new record.

## Under a shipping policy

The controller runs the [health checks](shipping-effects.md#a-destination) of a destination itself, so they cannot run the
probe. `--check` makes no call and looks at nothing. It reads the latest verdict that the owner's run left in the record.

```json
{"name": "canary", "expect": "verdict pass",
 "argv": ["/path/orrery-probe", "canary", "--plan", "/path/plan.json", "--record", "/path/record.json", "--check"]}
```

A failure exits 1 with its reasons. An undecided attempt, a missing record and a pass whose deadline has gone by print
nothing and exit 0, which Shipping reads as unknown. With `retrySeconds` in the policy, Shipping waits for a verdict that
is still being established.

## What it does not establish

- The activation diff, dry activation, the switch and any restoration belong to the activation helper.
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
| `TestProbeLostHolder` | A holder dies during the switch. Fresh remote commands pass and the session reads `done`. The phase fails, and so does a new attempt. |
| `TestProbePromotion` | A Shipping stage that reads the verdict promotes only the healthy canary. A session cannot run the probe. A wrong hash or revision, an absent package, an unreachable host, a broken baseline, a stale process, a delayed registration, a failed remote command, a silent node and an incompatible protocol do not promote. A probe killed while it waits keeps its deadline. |

Both hosts are process trees on one machine, so they report the same machine name. A run between real machines is still
owed before the first unattended rollout. A change under `scripts/` alone does not select these journeys in
`just check-changed`.
