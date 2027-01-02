# Run a specialist queue

[queue_run.py](../scripts/eval/queue_run.py) runs one engineering assignment or [specialist](eval-specialists.md)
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
Use one native `configs/NAME.json` per line with a single specialist or engineering variant and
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

## Per-agent directories

Each new worker receives its own randomly named, private snapshot under `Trees`.
This includes two simultaneous launches of the same case and a new run after
archiving a previous result directory. Find its actual workspace in the sealed
worker record. A resume keeps previously recorded attempts. Retain those
workspaces for verification.

Vada gives each step process private scratch space. Muse and Antigravity
use a temporary session directory for runtime and cache files. Codex and
Claude steps use a fresh directory inside the holder's private state. Reattaching
preserves active scratch space. Normal shutdown cleans it up. These paths
separate temporary files. Use the [isolated worker](eval.md#set-up-a-private-run)
to keep other trials and the private key inaccessible to the agent.

## When a comparison is invalid

The agent can return `harness_failure` for a broken shell, missing required fixture
or other evaluation problem that prevents a required observation. Describe the
operation, observed failure and missing evidence in the private summary. Report
a task blocker as `blocked`. A working test that demonstrates a defect remains
evidence about the implementation.

A report is a request for investigation. It never gives the candidate a pass.
The queue stops before the next dispatch. Preserve the entire run including
`worker-1.json`, the terminal status, tool evidence, runtime and usage. An
ungraded `eval compare --jsonl` remains available for accounting. Comparison
tables and graded comparisons fail for a reported harness failure, infrastructure
failure or unavailable requested verifier. Review failed steps in a multi-case
campaign even when later cases completed.

An independent reviewer can flag a suspect fixture, answer key or missing
evidence for a completed answer in the private grade file.

```json
{"blind-id":{"EvidenceConcern":"The expected output assumes a maximum absent from the agreement."}}
```

Supply the same file with `--grades` to question export, judging and comparison.
A pending concern blocks those operations. Keep the text private. A reviewer
should reproduce the issue against the frozen snapshot and the agreed behavior
without knowing the candidate. Record the decision and supporting evidence
separately. Preserve the original flag. If dismissed, use the reviewed grades
without the flag. If confirmed, correct and version the fixture or harness, then
rerun all affected peers on matched inputs. Retain erroneous model reports as
unsuccessful attempts and include all charges. Never drop one candidate's
unsuccessful attempt to improve its average.

## Blind and adjudicate one completed Discovery queue

Use [collect.py](../scripts/eval/collect.py) with Python 3.9+ and a trusted local
`vada` on PATH. Keep everything private outside Git. Both modes call only offline
`eval plan`, `blind --summaries` and `compare --jsonl`. They take a shared queue lock,
check the plan, manifest, seal and sole worker and reproduce both exports byte for
byte. Missing records or exports stop collection. Neither mode repairs the queue.
The manifest check matches the plan fingerprint and checks the format of the
policy digest. It does not independently verify the underlying policy.

Use the entire queue for **one case and repeat 1**. Each config must select just
that original `CaseIDs` entry, the requested split and the pack's absolute
`cases.jsonl` as its sole corpus. Match repository and timeout across cells.
Each model, effort, route and harness tuple can appear once per assigned
[specialist axis](eval-specialists.md). The bridge joins the comparison's pooled
ID through `key.json` to the original case and checks the sealed answer and prompt.
Supply a frozen private `--grades` JSON object with exactly one native assessment
per comparison `BlindID`. An empty assessment `{}` means no reported concern.
Any non-null `EvidenceConcern` blocks the batch. Grades supply no judgments here.

Choose new outputs outside the queue and pack. Freeze all inputs through merge.

```sh
umask 077
set -- --root "$root" --pack "$pack" --case case-10 --split development \
  --grades "$private/grades.json" --batch "$private/batch"
python3 scripts/eval/collect.py prepare "$@"
```

Keep `mapping.json`, the queue, grades, pack, command output and Study away from
adjudicators. A fresh private random seed and input digest generate opaque IDs.
Sorting by ID shuffles reports and summaries separately. `blind.json` gives the
neutral prompt, every submitted report mixed with Closure and verified evidence,
and every summary including empty ones. Historical proposals are excluded.
Structured axis, identity, source and timing fields stay private.

**Inspect all free text before sharing.** Wording, quoted instructions, anchors,
secrets and writing style can still identify a source. Redact a separate review
copy if necessary, preserve IDs and meaning, and record redactions privately.
Stop if safe review loses essential context. Give the human adjudicator that copy,
the blank `decisions.json` and access to the frozen agreement and snapshot.

- Decide `Clean` independently for the whole case. Use `yes`, `no` or `unknown`
  for every flag.
- For each opaque ID in `Summaries`, assess invented demand with an object such as
  `{"Demand":"no","Evidence":"The summary offers the ceiling as an option."}`.
  Both `yes` and `no` need nonblank evidence. For `unknown`, evidence may be
  `""`. An empty or whitespace-only summary cannot impose a demand.
- In `Issues`, enter each validated root once with unique `ID`, actual `Axis`,
  `Material` and nonblank `Evidence` citing verification. A clean case has none.
- For every ID in `Reports`, supply `Supported`, `Material`, `Actionable`, `Demand`
  and nonblank `Evidence`. Link supported reports to an `Issue` with matching
  materiality. Leave `Issue` as `""` otherwise. Every issue needs a supported link.
  A supported historical link establishes `Historical`. Identical `Claim`, `Anchor`
  and `Reproduce` triples must agree on support and issue across the pool, including
  historical evidence. Use the same issue for supported duplicates.
- Keep `DuplicateOf` on every report. Leave it at `""` during blind review and
  record which unsupported claims repeat, including paraphrases. After judgments
  are frozen, use the private mapping to group those copies within each review.
  Choose one canonical report per group and set each copy's `DuplicateOf` to
  its canonical report's opaque key in `Reports`. Both must have `Supported` set
  to `no`. Identical rejected copies in a review must share one canonical report.
  Leave the field empty on canonical reports and all other entries. Links across
  reviews, links to history, chains and cycles are invalid.

Save the complete decisions separately. Merge reconstructs the mapping and blind
packet from the frozen sources and checks both originals before writing a new file.
These checks detect edits and mismatches. They rely on trusted private storage.
Each review carries `SummaryDemand`, `SummaryEvidence`, measured integer `WallMS`
and an explicit `Findings` array (`[]` for silence). Only submitted reports become
findings, with their opaque report keys as IDs. Unsupported findings earn no issue credit.

```sh
python3 scripts/eval/collect.py merge "$@" --decisions "$private/answered.json" --out "$private/study.json"
vada eval pooled --input "$private/study.json"
```

Run the synthetic bridge checks with `python3 -B scripts/eval/test_collect.py`.
