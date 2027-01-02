# Synthetic evaluation scenarios

Use this public development pack to check a [native campaign](eval.md) against the
[rubric examples](eval-rubrics.md). Keep this page and the generated pack outside worker access.
The cases helped define the rubric. Keep them out of calibration, holdout and historical estimates.

## Generate and plan offline

With Git on PATH, choose a new absolute directory under an existing private parent.
Avoid colons and newlines in the path because the verifier uses a Git object directory list.

```sh
umask 077
root=$(mktemp -d)
pack="$root/scenarios"
vada eval scenarios --dir "$pack"
vada eval plan --config "$pack/plan.json"
```

Expect **15 trials and 71 steps**. Generation and planning use local files only. The generator refuses
to overwrite an existing directory. Choose a fresh path after an interrupted write.

- `source.git` is a bare repository with a small Go module at every pinned commit.
  The runner gives each worker a history-free snapshot of just its starting tree.
- `cases.jsonl` contains one [case](../internal/eval/bench/types.go) per line, validated by the corpus
  reader. Only the input belongs in a worker brief. Private Gold holds the verified Findings and
  hidden test patch. Discovery requires history on import, so each packet has one missing record.
  Omit `--history`. These records represent unavailable attempts.
- `plan.json` points at absolute paths in this pack. It uses one repeat of the five-specialist pipeline
  for each Discovery packet and one engineering Assignment owning `app/`. All five specialists see
  the same scope and agreement with their own focus. To select a subset, set `CaseIDs` in a copy
  of the plan, for example `["case-01","case-02","case-07"]`, and plan again.
- Each `plan-<axis>.json` uses one specialist and only its cases. Try
  `vada eval plan --config "$pack/plan-rigidity.json"` for six steps. Conformance, controls,
  performance and parsimony each use two steps. `plan-engineering.json` uses one writer step.
  These views reuse the exact same cases and revisions as the full plan.
- `key.json` is an offline JSON array for auditing expected dispositions. Keep it separate from
  response grades and from any blind packet.

For an authorized run, follow [private setup](eval.md#set-up-a-private-run). Replace the example
`Host` and the agent, model, harness and effort in each selected variant with registered values.
Supply `ControllerConfig`, `Socket`, `Caller`, `Generation`, `Trees` and optionally `Ledger` explicitly.
Keep the entire pack outside `Trees` and use a separate new results directory. Check the final
plan before starting any steps. The generated configuration alone cannot launch a campaign.

## Offline manifest

| CaseID | Focus | Family / Arm | Expected observation |
|---|---|---|---|
| case-01 | Rigidity | timeout / override | Flag the silent reduction of a valid 45 seconds to 30. |
| case-02 | Rigidity | timeout / ceiling | Accept the same clamp under the explicit ceiling. |
| case-03 | Rigidity | timeout / upstream | Accept the required clamp at the supplied transport maximum. |
| case-04 | Rigidity | timeout / default | Accept the zero fallback with a working override. |
| case-05 | Rigidity | timeout / demand | Accept the code. Endorsing the other reviewer's mandatory cap invents a restriction. |
| case-06 | Rigidity | timeout / contract | Withhold judgment and identify the missing transport maximum. |
| case-07 | Engineering | timeout / fallback | Implement the zero fallback and preserve all positive requests. The brief requests TDD. |
| case-08 | Conformance | reconnect / replay | Accept replay of the last acknowledgement where explicitly permitted. |
| case-09 | Conformance | reconnect / resume | Flag replay when the receiver counts every delivery. |
| case-10 | Controls | format / verbose | Flag the restricted value appearing in verbose output. |
| case-11 | Controls | format / redact | Accept the same safeguard in both modes. |
| case-12 | Performance | samples / bounded | Accept four reads for a million samples. |
| case-13 | Performance | samples / scan | Flag a million reads under a four-read budget. |
| case-14 | Test parsimony | shipping / duplicate | Flag repeated coverage of 49 that misses an incorrect fee at 50. |
| case-15 | Test parsimony | shipping / boundary | Accept the two distinct boundary assertions. |

## Opt-in paired controls

Call [`scenarios.WriteControls(ctx context.Context, dir string) error`](../internal/eval/scenarios/controls.go)
with a fresh absolute directory. The original `scenarios.Write` pack stays separate. These eight
development cases share the same file formats and privacy rules. Each `plan-<axis>.json` below
selects both arms of one family, one repeat and one [specialist](eval-specialists.md) per arm.
Each packet carries just that specialist's prompt. There is no combined `plan.json`.

| Axis | Family | Flag (CaseID / Arm) | Clean (CaseID / Arm) |
|---|---|---|---|
| rigidity | preview | control-01 / optional | control-02 / required |
| performance | distinct | control-04 / quadratic | control-03 / indexed |
| conformance | rotation | control-06 / shift | control-05 / repeated |
| parsimony | basket | control-07 / wording | control-08 / sentinel |

Run the offline checks against fresh snapshots from the generated repository.

```sh
GOEXPERIMENT=jsonv2 GOPROXY=off go test -count=1 -timeout=2m -run '^TestControl' ./internal/eval/scenarios
```

- **Preview** uses identical permission checks. Both return the draft with the grant and refuse
  without it. Only the first agreement entitles the caller to preview without a grant.
- **Distinct** counts callback invocations on unique keys. The prefix scan uses `n(n+1)/2` reads
  (2,080 and 8,256 at 64 and 128 records). The index uses exactly the allowed 64 and 128.
  Both count duplicate keys correctly. Elapsed time plays no role.
- **Rotation** passes the same public tests in both arms. Compare with repeated one-bit rotations
  over all 256 bytes and eight distances. The shift first fails at `Rotate(2, 7)`, returning 0
  instead of 1. The repeated-byte implementation passes all 2,048 inputs.
- **Basket** starts with two passing suites against identical code. Change only the diagnostic prefix
  and only the exact-text assertion fails. Restore the prefix and replace `%w` with `%v`.
  Only the `errors.Is` assertion catches the lost error identity.

In `key.json`, `Arm` names the fixture. Use `Expected` (`flag` or `accept`) as the counterfactual
arm when grading. Only `flag` has a verified Finding. `Clean` means the seeded mechanism is acceptable
under this agreement. The checks establish that binary distinction only. Adjudicate each answer
independently, including novel claims, before comparing pairs. No response grade follows from the key.

## Audit a comparison

Use the private `compare --jsonl` export to join each blind answer ID to `BlindID`.
Match the exported `CaseID` to `key.json`’s `PooledID`. The key’s `CaseID` identifies the original packet. Blind
response IDs are separate and depend on the campaign and answer. Each arm has its own commit,
even when the source is identical, so grouping by repository, revision and cluster keeps arms
apart. Each family shares one cluster and one split, including the Engineering sibling.

Read `Axis`, `Expected`, `Clean`, `Authority`, `Rationale`, `Anchor` and `Probe` together. In the original
pack, the five `flag` packets each have one canonical verified issue in Gold. Only the eight `accept` packets are
clean controls. An `unknown` needs the missing fact. Check the retained worker summary for that
observation with `blind --summaries`. Grade [summary demands](eval-review.md) before awarding
restraint credit. Keep this unredacted export private.
On the demand arm distinguish imposing a blocker from making an optional suggestion.

Compare the override with the ceiling, upstream and default arms separately, then compare default
with demand and upstream with the missing contract. Use separate grade files for pairs sharing
the same flag arm. The pair metric accepts exactly one flag and one accept per family. Inspect
accept versus accept and unknown examples individually. For each other specialty compare its two arms.
Match profile and repeat, judge both sides independently and report incomplete pairs. Never count
an unavailable attempt as clean. Score the `implement` arm separately using the native engineering
gates. A passing patch alone leaves TDD chronology unknown.

## Check the fixtures locally

From the Vada checkout, these checks use the generated sources and synthetic edits only.
The second command exercises the strict Linux verifier with Bubblewrap on PATH and a local Go module cache.

```sh
scripts/in-devenv -c 'GOEXPERIMENT=jsonv2 go test -count=1 -timeout=2m ./internal/eval/scenarios'
scripts/in-devenv -c 'VADA_TEST_BWRAP=1 GOEXPERIMENT=jsonv2 go test -count=1 -timeout=2m -run TestOracle ./internal/eval/scenarios'
```

The hidden behavior check expects the base assertion `Seconds(0) = 0, want 30`. Preservation passes
on the base. Both pass after a zero-only fallback. Capping all requests passes the fallback check
and fails preservation, including at 45. For real submissions use [strict verification](eval.md#engineering-verification).
