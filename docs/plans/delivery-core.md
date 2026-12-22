# Candidate delivery

22 December 2026 · [Owner decision](../decisions/0015-candidate-delivery.md) · [Rebuild history](delivery-rebuild.md) · [Journey agreement](journeys-agreement.md)

Work in `work/delivery-core`. The base `16bf17e4b` combines the measured rebuild at `8063af189` with provider support through `5854466f2`. Keep the live provider Change paused. Use direct, bounded tests on Vermissian and private Journey destinations. No live release or data removal in this cut.

## Path

```mermaid
flowchart LR
  B[Blueprints and agreement] --> E[Responsible Engineer]
  E -->|Delegate as needed| F[Fleet members]
  F --> E
  E --> C[Assembled candidate]
  B -->|Existing work and base| C
  C --> G[Required checks]
  G --> R[Independent acceptance]
  R -->|Specific finding| E
  R --> S[Shipper]
  S --> D[Director checks delivered behavior]
  E -.-> O[(Observations)]
  G -.-> O
  O -.-> R
  O -.-> D
```

## Implementation order

1. **Boundaries.** Retain the accepted agreement and revision, current owner, base and candidate, open assignments, immutable observations, findings and publication effects. Reuse the controller's authority and fleet admission. Delete redundant decision interfaces at their callers.
2. **Existing candidate.** Take a real revision relative to the agreement base. Gather missing before and after observations on the correct trees. Run applicable mandatory checks, independent acceptance, correction, private publication and combined conformance. Reject stale, unrelated, unreviewed or unidentified revisions. Never fabricate engineering history.
3. **Commissioning.** Give an Engineer the outcome and known constraints. Make investigation, test selection, delegation and repairs part of that assignment. Keep automated capture and attributable receipts. Avoid mandatory model turns for successful handoffs, metadata, individual evidence items or planning a simple assignment.
4. **Independent challenge.** Start from the agreement and assembled software. Cover conformance, security, performance, reliability and engineering quality in one investigation where possible. Preserve required specialists, unresolved findings, live evidence duties and protected outputs. Return concrete defects to the responsible Engineer.
5. **Fleet and correction.** Exercise interruption before and after an effect, independent contributions on eligible members, movement of the target and retained work. Check actual delivery at each destination. Keep owner decisions, pauses, budgets and the current release fences.
6. **Deletion and integration.** Trace callers before deleting duplicate prompts, interfaces and state. An accepted policy cannot silently lose its required checks. Keep one production path. Review remaining compatibility and data implications before any cutover.

## How we know

Use TDD on each boundary. In real private PostgreSQL Journeys assert the assembled Git revision, failing or preserved control, working behavior, exact role starts, physical commands, independent findings, release postconditions and owner interventions. Seed defects in the inputs only. Never seed delivery progress. Compare the mixed case with its [18 starts, 38 discoveries and 21 Go invocations](../research/2026-12-22/evidence-reuse.md). Count elapsed time and prompt size separately. Three to four starts is a hypothesis for simple work, never a runtime limit. Preserve the held-out skipped, non-discriminating, misleading and broken tests. Record measured deltas and exceptions before claiming success.

## Implementation record

The plan describes the destination. Mark a slice demonstrated only with its failing control, integrated revision, command and result. Independent review precedes a production merge. The previous [rebuild tracker](delivery-rebuild.md) retains historical measurements and outstanding migration questions.

### Integrated on 22 December 2026

The [measured run](../research/2026-12-22/candidate-delivery.md) covers implementation revision `35a02656c`. All 41 selected Journeys passed together with 683 checks. Project preflight against `16bf17e4b` reported zero issues. The build, evidence and planner package suites passed, alongside focused store, controller, interpretation, tool and Journey tests. The full repository release gate and production delivery remain untested here.

| Boundary | Failing control | Result at the integrated revision |
|---|---|---|
| Accepted assignment | Missing planner step blocked verification. Missing planner role parked an initial assignment. | A typed assignment settles the creation trigger and recovers after interruption. An absent step on an ordinary planner turn still earns no verification. No planner starts in the greeting or Blueprint happy cases. |
| Existing work | The offered-commit Journey caught an unexpected writer. | The controller checks the execution host, ancestry, scope, clean checkout and protected tests. The reviewer judges the assembled revision. The observer checks ancestry and tree identity after private publication. |
| Baseline | A completed observation that contradicted a prediction parked the assignment. | The Engineer receives the receipt. Timeouts stay unresolved. Passing controls, missing tests, broken builds and non-discriminating evidence have distinct controls. |
| Correction | A new confirmed defect or failed capture started an extra model. Four stalled-work cases failed when this turn disappeared. | The Engineer receives the concrete defect. A second failed repair exposes why help is needed. Unchanged retry keeps the 13 Go calls and four gates. Explicit remeasurement adds two calls and one gate. |
| Evidence | Live progress lacked the before and candidate receipts. A first implementation built the index on planner reads too. | Use `plan_get` with a Change and `part=progress`. The owner and Director get a per-Requirement index, including missing observations. The planner retains aggregate reads. |
| Independent acceptance | Earlier findings disappeared and the review prompt led with the author's account. | One release investigation starts with the agreement and keeps findings from labeled prior reviews. Required specialist reviews remain. A visually wrong CLI with green tests stops before publication. |

### Direct assignment with supporting evidence

On 22 December at `b2b9dcf14` the [mixed Journey](../journeys.md) went through the same assignment as the greeting. The Director attaches a regression, a passing control and a measurement to one Change. The controller uses the accepted task and agreement for both identification and control checks. It authorizes the blind question without loading prior observations. A single answer names the three assertions by index. A missing or duplicate index invalidates the batch. An uncertainty stays with its item. A changed solution or reordered evidence changes the question. Explicit corrections can still address one item.

The earlier [measurements](../research/2026-12-22/candidate-delivery.md) used a separate initial planner and three blind questions. The new run used scripted peers and real PostgreSQL, controller, fleet, Git and private publication. All 23 cases passed together with 363 checks. Times below come from `timing.wall` and include fixture setup and cleanup. Host load and concurrency vary. Starts count processes and prompt bytes sum all turns.

| Journey | Starts before → after | Prompt bytes after | Discoveries | Go test commands | Seconds |
|---|---:|---:|---:|---:|---:|
| `delivery-proposal` | 3 → 3 | 24,346 | 12 | 9 | 14.90 |
| `delivery-existing` | 2 → 2 | 17,413 | 12 | 9 | 15.73 |
| `blueprint-delivery` | 3 → 3 | 28,316 | 12 | 9 | 19.75 |
| `delivery-mixed` | 18 → 15 | 113,121 | 38 | 21 | 36.70 |
| `delivery-mixed-preservation` | 18 → 15 | 113,111 | 38 | 21 | 30.32 |
| `delivery-mixed-corrected` | 20 → 17 | 149,190 | 40 | 21 | 49.25 |

The mixed case used one Director, one Engineer and 13 verifier starts. The 13 cover three baselines, two gate recipes, one identification, six receipt assessments and independent acceptance. The forged quotation adds a planner, a verifier and two inventories. It keeps every physical test result. Skipped, uncompiled, control-only and non-discriminating evidence each stopped publication. The [discovery breakdown](../research/2026-12-22/evidence-reuse.md) still applies.

An earlier four-way run under contention hit a fixture cleanup timeout and an unexpected Warden start. The controller now drains before the local node exits. The two-way run passed with unchanged timeouts and model budgets. At `5e64afbcd` the mixed, preservation, corrected and zero cases also passed together at four-way concurrency with 55 checks. No Warden started in that run. The mixed case used 113,796 prompt bytes. The earlier Warden trigger under competing load remains unexplained.

The project dropped six old binding aliases while keeping the active stages, existing pins and mandatory gates. The controller now uses one manifest reader for the accepted base and ordered candidate release. The unused fallback that picked an individual step by kind is gone. Focused checks covered two commands of the same kind, a missing or malformed file, explicit contract steps and an unreadable candidate. Project preflight against `cc034942d` passed with zero issues. This pass added ten net lines of production Go excluding generated code and Journey fixtures. The savings so far are in model invocations and redundant interfaces. The full gate, production publication and independent review are still outstanding.

Reproduce from the development environment with a fresh report directory.

```sh
export ORRERY_JOURNEY_OUTPUT="$(mktemp -d)"
ORRERY_JOURNEY_PROOF=all go test -timeout 20m -parallel=2 -count=1 -v \
  -run '^TestJourneys$/^(delivery-mixed(-control|-corrected|-zero|-skipped|-uncompiled|-preservation)?|delivery-existing|delivery-proposal|delivery-policy(-retry)?|witness-(retry|command|correction|forged|direct|ambiguous|token|pause)|blueprint-delivery|ordinary-restart|fleet-work|delivery-interruption-effect)$' \
  ./internal/journeys/suite
```

### What still needs work

* The Director guide and smoke path commission an Engineer directly. Work without an assignment still invokes planning. Existing task records, split and dependency operations, exceptional rulings and required project policies have active consumers. The controller still owns complex fan-out. Autonomous delegation by one Engineer across arbitrary fleet members is unproven.
* The mixed policy still requires 12 intermediate judgments before independent acceptance. Consolidating those judgments needs a proof that one investigation preserves the blind challenge, controls, distinct receipts, correction and invalidation guarantees. Keep the mixed negative cases and explicit obligations intact when doing that work.
* Receipt links describe work at their own revisions. Use the assembled review and delivered evidence for acceptance. Older unlabeled reviews do not automatically contribute findings. The prompt requests dispositions for prior findings without enforcing a structured disposition per finding.
* This branch grew overall. Much of the added code exercises the new paths and their refusal cases. The removed work includes routine planner starts on direct assignments, unnecessary writer starts for eligible offers, predicted-output routing, routine recovery handoffs for clear defects, and duplicate repository path checks. Independent review and a cutover decision remain before production use.
