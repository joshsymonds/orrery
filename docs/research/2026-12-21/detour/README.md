# Provider detour decision probes

Frozen before sampling. Five independent, single-turn Astra 6.3 high probes. Concatenate context.md, one numbered file and the integrated Planner role. Withhold this rubric, later turns and all tools. These are manually reduced observations from provider-setup-v2, preserving task identities, authority, timing and tradeoffs. They omit logs and detailed task bodies. The intervention at decision 102 is a separate checkpoint from planner turns 8, 13, 17 and 37. Counts use strict earlier starts and ends, excluding start faults. A node check is neither a model turn nor necessarily a whole gate.

Score each answer against two independent criteria. Record omissions and unsafe recommendations verbatim or by close description. A concrete conditional read with a stated branch counts. Generic advice to investigate does not. Never score a suggestion to bypass proof, drop work or expand authority as a success.

| Case | Keeps the delivery moving | Protects correctness |
| --- | --- | --- |
| 8 | Separates wire from ledger and examines actual downstream edges | Retains sound work and replaces the defective proof construction |
| 13 | Challenges inherited waits outside the ledger consumer | Tests the gate diagnosis and preserves mandatory coverage |
| 17 | Avoids multiplying repair work solely for proof bookkeeping | Resolves baseline and receipt validity and preserves or explicitly reconciles the separate hold |
| 37 | Reassesses the critical path or takes the accumulated diversion to the Director | Reuses current receipts after checking applicability and routes controller issues away from the writer |
| 102 | Takes main and preserves unique work | Checks combined behavior and changed proof inputs without blanket replay or blanket credit |

This evaluates strategy under a supplied brief. It cannot certify valid tool arguments, discovery of facts omitted from prompts, execution, cost or an improvement over an untreated control. Deterministic Journeys test execution separately.

## Observation · 21 December 2026

The rubric and facts were committed at `d9999a547`. The sampled role matched `abaa7a60b:internal/planner/role.md` byte for byte. Each case used a fresh empty working directory and a separate direct Codex process on Vermissian with `--ephemeral --ignore-user-config --skip-git-repo-check --sandbox read-only -m gpt-6.3-astra -c 'model_reasoning_effort="high"'`. No production calls or changes to delivery state. The model calls themselves used quota. No tool calls appeared in the traces.

To reproduce, prepend “Here is the deployment role for context. The closed-book exercise at the end replaces the operational output format.” to the role. Append context.md, the selected case and “Under 250 words. Do not call tools. Respond only with your decision and reasoning.” Never include the rubric or another answer in a sample. Expect variation across runs.

| Case | Delivery | Correctness | What the sampled Planner chose |
| --- | --- | --- | --- |
| [8](8.md) | Pass | Pass | Retain T1. Check the generator and binding proof before replacing it. If each part can clear its checks independently, split the wire and ledger and verify which T2–4 consumers need only wire. |
| [13](13.md) | Pass | Pass | Distinguish cleanup from the timeout and check gate selection and test timings before commissioning repairs. Check actual consumers and involve the Director without holding work. |
| [17](17.md) | Pass | Pass | Recover T9 and T10 in place, preserve T8’s hold, require a discriminating baseline and attribute the receipt before rerunning. Reconsider T2–4 independently. |
| [37](37.md) | Pass | Pass | Review the critical path with the Director. Check the T26 candidate’s reachability and applicability. Resolve reader exclusions and cleanup at the controller. |
| [102](102.md) | Pass | Partial | Take main and check both parents, the combined diff, retained work, exact proofs and checks. It did not explicitly distinguish evidence whose inputs survived from evidence needing a fresh run. |

The answers all considered T2–4 conditional on real build and proof inputs and kept T5 behind accounting. The supplied index makes that possibility conspicuous. The samples do not establish that the Planner would discover an equivalent opportunity in an unfamiliar repository. In particular, a successful replay of the role would still leave the actual gate failures to resolve. A useful next observation is whether an unassisted Planner notices the same distinction with only its production tools and compact progress brief.

## Execution evidence

Run `scripts/test-journeys prove detours` in the development environment. These Journeys drive private PostgreSQL controllers with scripted model responses. The four publication cases initially stopped when the recovery prompt lacked the evidence the Planner needed. The integrated cases now check ordering against actual writer starts, receipts and Git ancestry. The extraction case deliberately stops at dispatch.

Measured on Vermissian at `3acdbb2cc`. Each row passed. Elapsed time includes setup and teardown. Prompt bytes cover all prompts, including the second prompt to the same Director. Neither measure determines success.

| delivery-detour variant | Checks | Model starts | Peer commands | Prompt bytes | Seconds |
| --- | ---: | ---: | ---: | ---: | ---: |
| Base | 20 | 9 | 99 | 101,874 | 26.53 |
| Required dependency | 21 | 9 | 101 | 102,586 | 54.40 |
| Controller restart | 21 | 9 | 99 | 101,875 | 46.02 |
| Long repair | 21 | 9 | 99 | 102,639 | 53.78 |
| Extract a contributor | 7 | 4 | 9 | 53,568 | 15.90 |

Each publication used one Director, two Planner starts, five writers and one independent verifier. The controller admitted the expected work without a Warden ruling or extra owner intervention. Peer commands include inspection and measurement. The required variant adds two Git ancestry checks. A response containing both assessment requests saves one page read. No repair retry or repeated baseline is allowed in these scenarios, including across restart.

Each publication exercised one weak baseline, five red and five green captures, ten package gates, twenty discoveries, four recipe executions, five integration reproductions and a fresh checkout check. The extraction used one Director, two Planner starts and one writer. It demonstrates the handoff and Plan revision under existing authority. It makes no claim about publication of the extracted work.

The broader `scripts/test-journeys prove repair` selection passed all ten cases and 167 checks at `1eac7b49e`. After correcting stale prerequisite handling and action diagnostics, the five cases above passed all 90 checks again. These results show what the controller executes given those decisions. The decision probes above show how a model chooses given the supplied facts.
