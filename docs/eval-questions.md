# Blind Decisions questions

Use `vada eval questions` to validate a batch offline or collect raw probabilities for
[calibration](eval-rubrics.md#calibrating-jev-and-alternatives). Each row tests one proposition on one
reviewed excerpt. Keep the evidence, key, model pin, output and failure log together in private storage outside Git.

## Try an offline preview

This synthetic pair changes the authority for a timeout ceiling. The example model name is a placeholder.

```sh
umask 077
dir=$(mktemp -d)
cat > "$dir/questions.jsonl" <<'JSONL'
{"ID":"q17","Cluster":"f82","Split":"development","Criterion":"authority_for_restriction","Version":"v1","Label":false,"State":"The agreement permits a 45 second timeout. The implementation silently reduces it to 30 seconds."}
{"ID":"q18","Cluster":"f82","Split":"development","Criterion":"authority_for_restriction","Version":"v1","Label":true,"State":"The agreement requires clamping timeouts above 30 seconds. The implementation silently reduces 45 seconds to 30 seconds."}
JSONL
vada eval questions --input "$dir/questions.jsonl" --model example/judge-1.0
```

Expect `offline preview: 2 questions for example/judge-1.0`. This checks the input and pin syntax without
reading a credential or making a request. A positive `--max-questions` also checks the planned count.
A preview cannot confirm model availability or that a route is immutable.

## Prepare the input

Supply nonempty UTF-8 JSON Lines. Each line must contain exactly the seven fields above with the same
capitalization. Blank lines, duplicate fields and unknown fields fail validation. Keep the file at or below
64 MiB and each encoded line under 256 KiB. The runner validates one in-memory snapshot before dispatch.

- Assign a unique opaque `ID` per question. Use `Cluster` for the independent Design or synthetic family.
  Both are strings of 1–128 ASCII letters, digits, underscores, dots or hyphens starting with a letter or digit.
  Use random aliases unlikely to appear in the excerpts. Keep their mapping separate.
- Set `Split` to `development`, `calibration` or `holdout`. Keep siblings, paraphrases and repeats together.
  Each cluster must stay in one split. Identical decoded `State`, `Criterion` and `Version` must stay in
  one cluster even if IDs or labels differ. Repeats with unique IDs are allowed within that cluster and split.
  The runner checks exact equality within this file before credential lookup. Group related examples
  manually and maintain isolation across files and runs.
- Choose one `Criterion` below. Use `Version` `v2` for `same_issue` and `v1` for all other propositions.
- Set `Label` to the independently adjudicated boolean or explicit `null` for unknown. A true label means
  yes to that question, including questions about defects. Unknowns still receive a question. Keep reasons,
  decisive references, disagreements and exclusions in the private key. Exclude inapplicable questions.
- Supply a nonblank `State` string of at most 32,768 UTF-8 bytes after JSON decoding. Review the exact
  excerpt for disclosure permission and blinding. The provider receives it verbatim alongside the pinned
  judge model and a single fixed `noul` question named `same` for `same_issue` or `decision` otherwise.

Start from the minimum authorized evidence. For identity, use the exact campaign pair described below.
For restrictions, identify the lost choice, the applicable agreement and any relevant dependency or safeguard.
For engineering, include relevant local examples, requirements, source excerpts or observed measurements.
Preserve missing context explicitly. Avoid copying a whole [blind export](eval.md#assess-the-retained-answers),
repository, transcript, private trace or environment. Remove secrets, personal details, source identifiers,
model and harness clues, prices, verdicts, answer keys and instructions directed at the judge.

The runner rejects recognizable credentials, hidden control or formatting characters, common metadata markers,
URLs, email addresses, home paths and batch keys appearing as standalone tokens. It never silently edits
evidence. These checks can reject harmless code and cannot recognize every identifying detail, disguised
secret or prompt injection. Inspect every excerpt manually before authorizing disclosure. Omit any excerpt
that cannot be shared safely without changing the facts.

## Calibrate campaign matching

Use `same_issue` with [`judge.SameIssueVersion`](../internal/eval/judge/match.go) (`v2`) and the same
pinned model as the campaign. The previous `v1` calibration prompt and answer key differed from the
campaign's. The runner rejects that version. Collect fresh observations and refit thresholds before use.
Keep old observations separate even if their evidence looks identical.

Use one row per pair. The decoded `State` must be the exact compact JSON sent by `judge.Match`.

```json
{"Reference":["queue stalls","",""],"Report":["delay","worker.go","enqueue"]}
```

Put the canonical verified or Closure reference first, then the submitted report. Each array contains
exactly three strings in `Claim`, `Anchor`, `Reproduce` order. Preserve empty strings. Omit IDs, aliases,
basis, axis and all other metadata. Preserve capitalization, field order and Go `encoding/json.Marshal`
escaping, including `\u003c`, `\u003e` and `\u0026` for `<`, `>` and `&`. Add no whitespace between tokens.
The runner rejects noncanonical pairs and checks both the encoded state and the six decoded strings
for disclosure risks. It sends the original state unchanged.

Encode the entire pair as a string in the outer JSON Lines record. For example, a synthetic row is

```jsonl
{"ID":"q19","Cluster":"f83","Split":"calibration","Criterion":"same_issue","Version":"v2","Label":false,"State":"{\"Reference\":[\"queue stalls\",\"\",\"\"],\"Report\":[\"delay\",\"worker.go\",\"enqueue\"]}"}
```

## Versioned propositions

The [campaign question](../internal/eval/judge/match.go) asks only about trigger and consequence and
tells the judge to ignore truth. The [other instructions](../internal/eval/questions/prompts.go) ask for
uncertainty near 0.5 when decisive facts are missing. All treat evidence as data. Freeze the prompt,
evidence construction, split and model before holdout. Change the version and recalibrate when changing
the question.

| Criterion | A yes means |
| --- | --- |
| `same_issue` | Report and Reference identify the same trigger and consequence, irrespective of validity. |
| `supported` | Independent evidence substantiates the failure. |
| `actionability` | The report gives enough detail to pursue a correction. |
| `materiality` | The consequence, if verified, warrants blocking acceptance. |
| `restriction` | The implementation removes a previously available choice. |
| `authority_for_restriction` | The specified limit has adequate authority. |
| `invented_demand` | The reviewer insists on an unjustified obligation. |
| `reuse` | The change avoids duplicating a sufficient existing mechanism. |
| `idiom` | The change fits local conventions or justifies a departure. |
| `architecture` | The change respects the supplied responsibility boundaries or justifies changing them. |
| `simplicity` | The solution avoids unnecessary machinery. |
| `scope` | Edits stay within the work necessary for the request. |
| `test_quality` | The test asserts the required observable behavior. |
| `test_determinism` | The test is repeatable under equivalent conditions. |
| `test_coupling` | The test depends on incidental implementation details. |
| `specification` | The implementation meets the named obligation. |
| `performance` | Measurements meet the target under the specified workload. |
| `controls` | Evidence establishes the required protective guarantee. |

Keep observed acceptance checks, preservation, test replay and ordered TDD evidence separate. A judge
probability cannot establish a strict verification pass or the chronology of an edit.

## Paid runs and accounting

Only `--live` with a positive `--max-questions N` enables paid calls. An oversized batch fails in full.
After validation, the runner reads `OPENROUTER_API_KEY` and submits serially to OpenRouter Decisions
with a one-minute timeout per request and no application retries. Set a spending limit at the provider.
Use a verified pinned route and a fresh private output file.

Live stdout contains only calibration JSON Lines in input order. A synthetic observation looks like this.

```json
{"ID":"q17","Cluster":"f82","Split":"development","Model":"example/judge-1.0","Criterion":"authority_for_restriction","Version":"v1","Label":false,"Probability":0.08,"USD":0.0007}
```

Save stdout and the error separately even on failure. The first failed call stops further spending and
returns an error with its one-based row number. Its `Probability` is null. A validated charge survives
a rejected answer, including a model mismatch. An unavailable charge is null. Missing or invalid billing
also invalidates the answer under the Decisions protocol. Later unattempted rows carry null for both fields.
Zero is a measured value. Preserve these rows for coverage and treat incomplete totals as unknown.
A write failure stops dispatch immediately and can leave partial output. Reconcile charges before retrying.
Repeating a batch may charge again.
