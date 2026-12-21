# What the planner and verifier need up front

21 December 2026 · Follow-up to the [model interface audit](model-interfaces.md)

In the direct witness Journey, two planning turns and nine verifier starts accounted for 204,095 of 211,092 prompt bytes. The return audit had made the Engineer's ordinary handoff 17 bytes. Its input and response were already a small fraction of the whole.

## Decisions

**Planner.** Keep one shared prefix across turns. Include the owner's priorities, the planner's authority, how to read the agreement, the task and evidence formats, the verification choice and a short description of each action family. Keep live information in the turn. This includes the exact trigger, parked work and previous attempts, the effective agreement index, unanswered questions, spend, known failures, current task versions and available writers. Question calls and gap declarations still add their own instructions when offered. The planner still decides which actions to take.

For less common details, the [brief](../../../internal/planner/role.md) names ten topics. For example, `change_get {"id":"<Change id>","part":"planner/wait"}` gives the wait condition formats, deadlines and answer consequences. These are instructions shipped with the client. The [reader](../../../internal/planner/guide/guide.go) has no store dependency. A manual lookup neither reads Change history nor confirms an id. The same item-key and page checks still apply. Real Change and agreement reads continue to enforce their own authority. When upgrading, the client serving step tools must include the referenced parts.

The brief stopped quoting pre-replacement task costs as estimates for new work. It still explains how a new dependency consumes wall time and asks for current evidence. The wording tests cover the reference as well as the brief. The input tests check which rules actually reach the planner without a lookup, including automatic base selection and the division of responsibility between Engineer and verifier.

| Planner fixture | Before, instruction bytes | After, instruction bytes |
|---|---:|---:|
| Creation | 35,314 | 14,316 |
| Owner answer, park, release or review | 46,087 | 14,316 |

The instructions are byte-identical across the five fixtures. A provider may still see a different prefix because of its own framing, tools and other system instructions. Only usage records can show a cache hit. A model that needs a reference page spends a tool call and receives the page text. That tradeoff is most relevant on recovery turns.

**Verifier.** The first proof index page is in ledger order. Its entries need not describe the assigned work. Keep the snapshot, availability and continuation. Use `proof_get` at that snapshot to inspect cited records or to retrieve the first index page without a continuation. The [prompt builder](../../../internal/enginehost/proofmodel_input.go) carries the relevant stage, assertion, obligations and evidence references. A selection still includes the history page with its costs, failures and continuation. A batch keeps its claims, sampling restrictions, uncertainties and eligible observation ids per row. The host still checks each choice against that row's original request.

Only the model-facing representation abbreviates repeated scopes and identities. The controller preserves the original records for authorization, answer validation, recovery, replay and the Director's structured assessments. The same authority applies to Blueprint departures and personal confirmation. A test execution and the assertion it was meant to establish still receive independent verdicts.

## Direct witness measurements

The integrated tree at `b092c077c` exactly matched the isolated snapshot `07ae37c72`. Compare it with the prior interface run at `4343fb89f`. The same delivery kept 13 model starts across 14 turns (two in one Director session), passed all 13 assertions and recorded 12,076 reply bytes. It kept the same three direct, eleven recipe, one gate and one checkout Go invocations.

| Role | Starts in both runs | Input before | Input after | Bytes saved |
|---|---:|---:|---:|---:|
| Planner | 2 | 99,057 | 46,288 | 52,769 |
| Verifier | 9 | 105,038 | 62,288 | 42,750 |
| Engineer | 1 | 6,167 | 6,167 | 0 |
| Director | 1 | 830 | 830 | 0 |
| **Total** | **13** | **211,092** | **115,573** | **95,519** |

This was a 45.2% reduction in the measured input. Wall time was 59.22 seconds for the earlier run and 79.66 seconds during the concurrent suite. Different parallel load and scripted peers prevent a conclusion about speed. Exact byte counts also vary with evidence and identifiers.

The focused verifier fixtures separately exercised a filled index. An assessment fell from 6,694 to 3,700 bytes. A selection fell from 7,595 to 5,090 bytes. The tests require the actual assertion, stage, authority, row-specific uncertainties and read pin even if they cost bytes.

## Full suite comparison

The previous full suite at `b99d0dfee` and the integrated snapshot each passed the same 58 scenarios, 778 assertions and eight suite controls. The per-scenario counts of distinct attempts by role were identical. The [timeline](../../../internal/journeys/timeline/timeline.go) counts an attempt once per role and attempt id. Multiple prompts can share that attempt.

| Scope | Attempts in each run | Prompt bytes before | Prompt bytes after | Reduction |
|---|---:|---:|---:|---:|
| Planner | 57 | 2,617,956 | 1,323,399 | 49.4% |
| Verifier | 119 | 1,744,177 | 1,131,292 | 35.1% |
| **All roles** | **398** | **5,082,367** | **3,174,837** | **37.5%** |

41 scenarios used fewer bytes and 17 were unchanged. All 292 Go test invocations remained, including 32 gates. One scenario accounted for the difference in prompt turns (461 to 460) and command counts. In [fleet-holder-loss](../../../internal/journeys/suite/partition_test.go), the first run recorded the optional Director recovery turn that reads the placements file with `cat` when the send races with notice of the loss. In the second run that read was unnecessary. Both runs confirmed the worker wrote each placement exactly once and in order. The scenario had no planner or verifier. Its 77-byte difference is incidental.

After the suite, `9a0b5c749` named the existing two-citation minimum and strengthened test fixtures. The planner tests, compact verifier tests and preflight passed on those edits. The prompt text and delivery behavior stayed the same.

## How to reproduce

Run `scripts/test-journeys case witness-direct` on each clean revision in the development environment. For coverage across deliveries, run `scripts/test-journeys all`. The script prints the private report directory. From that directory, read the role totals without printing model payloads.

```sh
jq '{
  revision: .Revision,
  attempts: .timing.attempts,
  turns: ([.Events[] | select(.Kind=="prompt" and .Phase=="start")] | length),
  promptBytes: .timing.promptBytes,
  replyBytes: .timing.replyBytes,
  inputs: ([.Events[] | select(.Kind=="prompt" and .Phase=="start")]
    | group_by(.Role) | map({key: .[0].Role, value: (map(.Bytes) | add)}) | from_entries)
}' witness-direct.json
```

Timing and byte totals are observations. Correctness depends on the named assertions, outcomes, identities, proof and command counts and the absence of unexpected work. Scripted responses exercise the real delivery path offline. They do not estimate how often a live model will request a reference, how well it will reason, or how much a provider will charge.
