# Run a specialist queue

[queue_run.py](../scripts/eval/queue_run.py) runs one [specialist](eval-specialists.md)
at a time using the native [campaign commands](eval.md). Use Python 3 on Unix, a
private directory outside Git and a filesystem that supports directory locks.

## Try it offline

From the repository root, split the [synthetic controls plan](eval-scenarios.md) into
one config per case.

```sh
umask 077
root=$(mktemp -d)
vada eval scenarios --dir "$root/pack"
mkdir "$root/configs"
python3 - "$root" <<'PY'
import json, pathlib, sys
root = pathlib.Path(sys.argv[1])
plan = json.loads((root / "pack/plan-controls.json").read_text())
with (root / "ordered.list").open("x") as order:
    for case in plan["CaseIDs"]:
        print(case, file=order)
        cell = dict(plan, CaseIDs=[case], MaxSteps=1)
        (root / "configs" / (case + ".json")).write_text(json.dumps(cell))
PY
python3 scripts/eval/queue_run.py "$root" --plan-only
```

Each line of `ordered.list` is a unique name matching `[A-Za-z0-9][A-Za-z0-9._-]*`.
Use one native `configs/NAME.json` per line with a single specialist variant and
one repeat. Keep the complete corpus. The driver runs `eval plan` for every name
before dispatch, requiring one trial and one step. `--plan-only` checks plans and
retained runs without invoking hooks, starting steps or writing exports.

## Dispatch and stop

For paid work, first [configure the isolated controller](eval.md#set-up-a-private-run)
and freeze the inputs. Run with `vada` on PATH or supply a command prefix as
separate arguments. The prefix must pass through stdout and the exit status.

```sh
python3 scripts/eval/queue_run.py "$root" --vada ./cmd ctl vada
```

One driver holds the root lock. Create `"$root/pause"` to stop before the next
dispatch. The current run finishes. Remove the file and invoke the driver again
to continue. Leave all other queue files unchanged while it runs.

- The driver reserves `logs/NAME/` before `eval run`. Combined output goes to
  `pending`, renamed to `run.log` after success and validation.
- Vada creates `runs/NAME/`. The driver checks `000001/seal.json` against the plan
  fingerprint and `result.json`. The trial and sole worker must be complete,
  with a certain `done` outcome and the expected profile and resolved model.
  Antigravity may append the configured effort once.
- `eval blind --summaries` writes `blind/NAME.jsonl`. Summaries can identify the
  worker. `eval compare --jsonl` writes `comparisons/NAME.jsonl` with the private
  identity mapping. Keep both private. A restart regenerates missing exports
  from valid runs and checks existing exports without overwriting them.

Unknown entries in the managed directories, unfinished launches, invalid results
and command errors stop the queue. The driver never resumes or retries a step.
Even a launch with no run directory may have reached the controller. Preserve
the logs and records, reconcile the controller state and use a fresh queue for
any deliberate retry.

## Optional operator checks

Pass `--pre-hook PATH`, `--post-hook PATH` or both. Each is an executable path
relative to the invoking directory or absolute. Hooks run directly with the
caller's environment, working directory and terminal streams. No shell expansion
or hook discovery occurs. Use a script for shell or quota checks.

- `PATH ROOT NAME pre` runs before reserving a new dispatch. Exit zero to proceed.
  Creating `ROOT/pause` and returning zero stops cleanly before launch.
- `PATH ROOT NAME post EXIT_CODE` runs when the run command returns, including
  nonzero exits, before validation and export. A negative code denotes a signal.
  To stop after this cell, create `ROOT/pause` and return zero.

`ROOT` is absolute. Any hook failure stops the queue with an error. A failed
post-hook leaves the dispatch pending for inspection. Retained runs skip hooks.
