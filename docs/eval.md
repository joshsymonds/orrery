# Native evaluation campaigns

Use `vada eval` to compare registered model and effort settings on frozen engineering briefs and Review Discovery groups. The CLI runs ordinary [Vada steps](reference.md#step-lifecycle) with tools. It never commissions a Design or publishes a change. Discovery experiments cover the investigation stage. They provide no evidence about later Materiality, correction or Closure stages.

See the [rubric and calibration plan](eval-rubrics.md) for specialist comparisons, evidence requirements and controlled cases.
Follow the [specialist judgment protocol](eval-calibration.md#specialist-judgment-protocol) for the pinned readers, blind audits and live Astra baseline.
See [invalid comparisons](eval-queue.md#when-a-comparison-is-invalid) for agent-reported harness failures, private evidence concerns and audit exports.
Use the [queue driver](eval-queue.md) to schedule individual assignments and [export judge inputs](eval-question-export.md) from native answers.

For an open-ended specialist comparison, [pool discoveries](eval-yield.md) across
all profiles. Run `vada eval pooled --input study.json` after independent adjudication.
Use [matched controls](eval-scenarios.md#opt-in-paired-controls) to measure detection
and restraint where the outcome is established separately.

## Explore the rubric offline

Generate [controlled examples](eval-scenarios.md), preview [blind questions](eval-questions.md)
and check the [calibration report](eval-calibration.md) from the repository root. This sequence
starts no model turns and uses no credentials.

```sh
umask 077
private=$(mktemp -d)
vada eval scenarios --dir "$private/pack"
vada eval plan --config "$private/pack/plan.json"
vada eval questions --input internal/eval/testdata/authority.jsonl --model example/judge-1.0
vada eval calibrate --input internal/eval/calibration/testdata/synthetic.jsonl
```

The [twelve starter propositions](../internal/eval/testdata/authority.jsonl) exercise defaults,
mandatory constraints, missing authority, optional advice, reuse and tests. Read each State before
looking at its Label. The labels express proposed boundaries for discussion. All are development
examples. The independent seven-row calibration fixture deliberately lacks enough evidence to
enable automatic decisions. To calibrate on real judgments, collect disjoint families as described
in the [calibration guide](eval-calibration.md). A live questions batch writes rows in exactly the
format calibrate reads. Keep those rows and the owner adjudications in private storage.

For a scored replay, use [Engineering evidence](eval-engineering.md) and [Review grades](eval-review.md).
Add each assessment under the original blind ID. Keep the original config and corpus unchanged.
Use `vada eval compare --config "$config" --dir "$dir" --grades "$grades" --jsonl` to export
one measured trial per line instead of the table. The export applies the same validation as the table.
It contains model identities and a private mapping from `BlindID` to pooled `CaseID`. Unavailable
answers have an empty `BlindID`. Keep this mapping from judges. Send only reviewed blind excerpts. Baseline differences
require the table format.

## Plan offline

Keep inputs, outputs, patches and reference answers outside Git in a private directory. The corpus consists of JSON Lines in the [case format](../internal/eval/bench/types.go). Each case pins a repository alias and full starting commit. Cluster by Design and assign each cluster to exactly one split. The importer validates the whole corpus before selection. Use a complete brief. A truncated historical prompt can hide an important constraint and a successful historical answer alone does not establish correctness.

The following synthetic configuration shows a paired Discovery comparison and one writing Assignment. Paths and identities are examples.

```json
{
  "Corpus": ["/private/cases.jsonl"],
  "Repos": {"demo": "/private/sources/demo"},
  "OwnedPaths": {"demo": ["internal/parser/"]},
  "Split": "development",
  "CaseIDs": ["example-review", "example-fix"],
  "Variants": [
    {"Agent":"eval-neon","Harness":"antigravity","Model":"gemini-4-neon-high","Effort":"high","Pipeline":"five"},
    {"Agent":"eval-neon","Harness":"antigravity","Model":"gemini-4-neon-high","Effort":"high","Pipeline":"specialist-performance"},
    {"Agent":"eval-neon","Harness":"antigravity","Model":"gemini-4-neon-high","Effort":"high","Pipeline":"engineering"}
  ],
  "Repeats": 1, "Parallel": 5, "MaxSteps": 7, "TimeoutSeconds": 1200,
  "Host": "sandbox",
  "ControllerConfig": "/private/controller/config",
  "Socket": "/private/vada-eval/sessions.sock",
  "Caller": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
  "Generation": 0,
  "Ledger": "/private/controller/state/ledger.db",
  "Trees": "/evaluation/worktrees"
}
```

```sh
umask 077
config=/private/campaign.json
dir=/private/results
vada eval plan --config "$config"
```

Planning only reads the configuration and corpus. It prints the trial and step counts and a fingerprint. Omitting CaseIDs selects all compatible cases in the specified split. MaxSteps bounds candidate launches. A step may take multiple model turns. TimeoutSeconds limits each trial including preparing worktrees and waiting for available worker slots. No extra output token ceiling is imposed. Enforce any spending limit at the provider. Subscription draw and routed charges are different measures.

## Set up a private run

Run the CLI beside a dedicated Vada controller. Use its XDG_CONFIG_HOME as ControllerConfig. Its directory `vada/` contains hosts.toml, role-definitions.toml and optional routing.toml. Give the controller a name and register a distinct sandbox node. The controller's private Unix socket must end in `vada-eval/sessions.sock`. Set the directory to 0700 and the socket to 0600. Global socket flags and ambient login sessions do not select this controller.

For [GPT-6 Sol + Daybreak](eval-daybreak.md), use the explicit Codex selector with an empty `Agent`. This selection goes directly to the native harness.

Register each named evaluation role on the controller and install its [provider harness](provider-sessions.md) on the node. For example, add this role to role-definitions.toml.

```toml
[eval-neon]
harness = "antigravity"
model = "gemini-4-neon-high"
effort = "high"
```

Use the resolved names and pin versions and tool permissions. An unregistered provider requires its own supported Vada route. The evaluation runner has no raw API fallback.

Reserve a disposable ordinary caller on that installation. Stop its live session explicitly with `vada session stop ID`. Check `vada session inspect ID` for stopped state and the current generation. Keep it stopped. An idle shutdown can resume on notifications. Do not reuse the caller after the experiment because step-end messages can remain pending.

The execution host must see the prepared Git directory at the same absolute path, including its private object store. Provide an existing canonical Trees directory. Isolate each worker's filesystem, provider home and network. Permit the harness and its required services. Keep the source repositories, other attempts, controller credentials, private corpus, outputs, grader and publication credentials inaccessible. Vada validates remote host registration. The deployment enforces the mount and process boundary. Ordinary writing steps have node-user authority. A Git worktree alone provides no such isolation.

```sh
vada eval run --config "$config" --dir "$dir"
# After interruption
vada eval resume --config "$config" --dir "$dir"
```

Run requires a new private results directory under an existing parent. Resume checks the ordered corpus, configuration, controller roles, routing, hosts and sealed results. A damaged or uncertain attempt requires controller reconciliation. Inspect its step ID, workspace and private records before scheduling any further paid work. Preserve the original directory and use a new campaign for deliberate retries.

Each trial retains the worker records, result and checksum. Each independent worker starts from a new parentless commit with the exact original Git tree. An Engineer edits, tests and commits in a linked worktree. Vada checks ownership and cleanliness. The runner captures the committed patch and retains the tree. Discovery uses a read-only step. The transient detached checkout is cleaned up by Vada and the frozen starting tree remains available.

| Pipeline | Independent assignments per group |
|---|---|
| [specialist-AXIS](eval-specialists.md) | One original specialist prompt on its own, e.g. `specialist-rigidity` |
| five | Original specialist prompts for conformance, rigidity, controls, performance and test parsimony |
| three | Conformance with controls, performance alone, rigidity with test parsimony |
| engineering | One writing Assignment with the configured owned paths |

The retired generalist pipeline can only be read with `blind` and `compare` on archived
results. Create a fresh specialist campaign for new work. Existing records keep their
original labels and blind IDs.

## Assess the retained answers

```sh
vada eval blind --config "$config" --dir "$dir" --history > /private/answers.jsonl
vada eval compare --config "$config" --dir "$dir" --history
vada eval compare --config "$config" --dir "$dir" --history --grades /private/grades.json --verify
```

Blind exports contain a stable response ID, the kind, prompt and answer. They omit trial metadata, summaries and reference evidence. Inspect free text for identifying details before showing it to a judge. For private inspection of native Discovery answers, add `--summaries` to include unredacted worker summaries. This preserves blind IDs. Keep an immutable copy of the original run and summaries with the grades because the ID alone does not authenticate that additional text. Completed historical answers participate when recoverable. A missing historical commit or submission stays ungraded. History is observational. Its environment and earlier tools can differ from the replay.

For Discovery, include every sibling group in the corpus, even when selecting only some with CaseIDs. Grouping uses the repository, Candidate revision, cluster, profile and repeat. It gives a sibling credit for recovering an issue elsewhere on the Candidate. Partial selections carry a `-packet` suffix. Compare equivalent units. Keep commissions, initial corrections and subsequent corrections separate. An independently scoped brief needs its own baseline.

Supply grades as one private JSON object keyed by blind ID. Use the [grade fields](../internal/eval/score/score.go). A manual finding match refers to a canonical ID from the held-back evidence. For example, these two entries grade a Discovery report and an engineering answer.

```json
{
  "example-discovery-id": {
    "Grades": {"Findings": {"r1": {"Manual": {"Outcome": "match", "ID": "issue-a"}}}}
  },
  "example-engineering-id": {
    "Grades": {"Maintainability": 0.8, "Scope": 1, "Tests": 0.5}
  }
}
```

Freeze evidence aliases, clean controls, judge and thresholds before comparing variants. Use separate calibration Designs and audit matches, abstentions, novel claims and false positives blind. Report per-axis recall and precision separately. The scorer collapses duplicates. Only verified and Closure-backed references contribute to known recall. Unknown judgments remain unresolved. Success requires observed behavior and preservation. A historical patch supplies no automatic quality credit.

### Optional paid matching

The matching command `judge` and explicit `questions --live` batches use OPENROUTER_API_KEY. It submits one bounded claim pair at a time to OpenRouter Decisions. Review the text and disclosure permissions first. Invoke it explicitly for one completed Discovery answer, with a pinned model and a maximum number of comparisons.

```sh
vada eval judge --config "$config" --dir "$dir" --history --id "$answer_id" \
  --model "$pinned_judge" --max-questions 40 > /private/matches.json
```

When multiple evidence IDs represent the same verified issue, pass `--grades /private/key.json` to the judge. Put a direct alias-to-canonical ID map in `Grades.Aliases` under the blind ID. Matching validates and removes aliases before counting questions or dispatching. The same file may carry frozen thresholds and independent grades.

This returns proposed probabilities, measured judge cost and `QuestionVersion` (`v2`). Use the matching [question and evidence contract](eval-questions.md#calibrate-campaign-matching) for calibration. Compare accepts legacy unversioned grades on their own and rejects mixed versions or inconsistent judge models. Keep legacy thresholds separate.

Save the returned assessment under its blind ID. Save the output even on a failed call for accounting. Repeating the command can incur another charge. Merge the objects by blind ID. Before grading probabilities, supply calibrated `Grades.Thresholds` with `Reject` and `Accept` and independent `Supported` evidence for each report. A single confident match needs confident rejection of all alternatives. A probability alone cannot establish a valid Finding.

### Engineering verification

For offline database fixtures see the [optional PostgreSQL runtime](eval-runtime.md).
Use the same runtime for both sides and record which tools were available.

`compare --verify` runs eligible Go oracles under Linux Bubblewrap. Use the target project's Go toolchain on PATH with its dependencies cached locally. The original historical examples require Go 1.26. The verifier runs the hidden behavior and preservation tests on the frozen base and on the actual patch. The base must fail the intended behavior check and pass preservation. The verifier accepts only the known test command format and protects existing test fixtures and dependency choices. A missing prerequisite, changed fixture or broken baseline leaves those gates unknown and records zero for `verification_available`. Inspect these cases separately. Use `VADA_TEST_BWRAP=1 go test ./internal/eval/verify` to exercise the real sandbox.

## Read the tables

Each section separates the split and kind. Completion means the step protocol finished successfully. Quality depends on the grades. `first_round` distinguishes successful returns with no send-back from successes after correction. The private records retain the controller's check history, reason and step ID. Wall time includes preparation and waiting. Discovery replay sums serial packet intervals. Historical comparisons use the original first start and last finish to account for overlapping packets.

Route identifies the configured Vada host and registered agent. It cannot attest to a downstream provider or gateway failover. Use pinned routes without failover for provider comparisons. Ledger totals use exact step attribution and exclude the caller and other steps. Missing readings stay unknown. List cost, measured routed charges and judge cost have separate columns. Observed tokens include input, output and cache usage. Sources with incomplete reports can undercount.

Use `--baseline /private/profile.json` with the exact Model, Effort, Harness, Route and Pipeline strings of one row for paired differences. Compare the same cases and repeat numbers. The table reports coverage, p50 and p90 elapsed time, and cluster intervals only when the data support them. Two Designs cannot establish general superiority. There is no composite score or automatic winner.
