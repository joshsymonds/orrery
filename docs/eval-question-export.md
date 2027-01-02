# Export specialist questions offline

Use [questions.py](../scripts/eval/questions.py) with a [synthetic scenario pack](eval-scenarios.md)
and retained native answers. It builds **unreviewed development inputs** for the
[specialist protocol](eval-calibration.md#specialist-judgment-protocol). It uses only Python 3's
standard library, reads no credentials and makes no requests. Keep all files private outside Git.

## Select exports

Set `root` to the parent of `blind/` and `comparisons/`, and `pack` to the matching directory
containing `cases.jsonl` and `key.json`. If preparing the exports, use the same campaign config
and absolute run directory for both commands. Choose a fresh name for each pair.

```sh
umask 077
mkdir -p "$root/blind" "$root/comparisons"
name=rigidity
vada eval blind --config "$config" --dir "$run" --summaries > "$root/blind/$name.jsonl"
vada eval compare --config "$config" --dir "$run" --jsonl > "$root/comparisons/$name.jsonl"
```

From the repository root, select only the filename stems to include. Repeat `--name` for
additional pairs, for example `--name rigidity --name controls`. Output requires a new directory
under an existing parent. After a failed write, discard the partial batch and use a fresh path.

```sh
out="$root/questions-01"
python3 scripts/eval/questions.py --root "$root" --pack "$pack" --name rigidity --out "$out"
```

The exporter joins blind `ID` to comparison `BlindID` within each name, then comparison `CaseID`
to key `PooledID` and key `CaseID` to the original case. Duplicate or unmatched answers fail.
Engineering contributes no questions. Empty blind IDs count as missing answers. Retain the
comparisons to account for these attempts and for completed answers with no excerpts.
The blind ID does not authenticate the added summary. Freeze the original files together.

The generated pack already has canonical evidence. If aliases apply, supply the frozen
[native key](eval.md#optional-paid-matching) with `--grades FILE`. Include every selected Discovery
blind ID. Only `Grades.Aliases` is used. Give every answer for a pooled case the same direct map.

## Inspect the output

- `same_issue.jsonl` contains one v2 question per Finding and canonical verified or Closure
  reference, in report then evidence order. Each [pair](eval-questions.md#calibrate-campaign-matching)
  puts Reference first. Candidate evidence and aliases supply no targets.
- `invented_demand.jsonl` contains one v1 question per Finding and a separate one for each
  nonblank response summary, even with zero Findings or references. Each includes the case
  prompt. The timeout discussion appears separately as another reviewer's quoted proposal.
  Native summaries can combine several workers. Keep the full text together.
- `mapping.jsonl` joins question `ID` to export `Name`, `BlindID`, original `CaseID`,
  `FindingID` and `ReferenceID`. A null reference marks a demand. Both IDs null mark a summary.
  Keep this crosswalk and the scenario key away from readers.

Both batches use blind ID order across names. Opaque question IDs bind the answer, proposition,
version, source IDs and exact state. Cluster aliases keep siblings and repeats together.
All labels are null. An expected scenario outcome cannot label a worker's wording.

**Inspect every State before disclosure.** Check permissions, identities, secrets, instructions
and missing context. Identify the choice a mandatory rule would remove and check relevant
constraints. Optional suggestions alone are harmless. Keep insufficient evidence unresolved.
Exclude unsafe excerpts and account for omissions privately. Freeze the reviewed batches.

## Validate without submitting

Run [native offline previews](eval-questions.md#try-an-offline-preview) on each nonempty batch.
An empty file means zero applicable questions. Use the identical pair file for both readers.

```sh
vada eval questions --input "$out/same_issue.jsonl" --model typesafe/jev-1.16-20261216
vada eval questions --input "$out/same_issue.jsonl" --model liquid/d1.3-ultra-20261130
vada eval questions --input "$out/invented_demand.jsonl" --model nace-ai/drex-max-v2-20261214
```

A preview cannot authorize disclosure. Leave any separately authorized paid dispatch to
`vada eval questions`. Keep each reader's observations independent. Audit abstentions,
disagreements, unmatched claims and a blind sample of decisions before [grading](eval-review.md).
