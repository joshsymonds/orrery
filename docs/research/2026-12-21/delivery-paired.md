# Two contributions, one joint check

On Vermissian at `2a36f17d6` all 68 required assertions passed. The old controller spent a gate, a triage and a Planner turn on the opening alone in **both** two-writer trials. The new controller waits for both contributions before checking the combined greeting. The intentionally bad closing still failed the full check. Recovery brought back only the closing author. The opening commit, gate and receipts survived.

## Reproduce

In a clean worktree at `f3ce09888` run each of these private cases. Expect failures of `combined-first`, `combined-recovery`, `delivery-work`, `verification-work` and `go-test-invocations`. Inspect `pair-check` phase and outcome in each JSON report. The observer checks commit ancestry independently in Git. The first gate includes only `opening` and fails. The second includes `opening+closing`. In the correction case the third includes `opening+closing-again`.

```sh
scripts/in-devenv -c 'scripts/test-journeys case delivery-paired-two'
scripts/in-devenv -c 'scripts/test-journeys case delivery-paired-repair'
```

On the integrated tree run `scripts/in-devenv -c 'scripts/test-journeys prove delivery-paired'`. This includes the [one-assignment control](delivery-moving-base.md#b3-one-assignment-control), both two-author cases and targeted Planner, PostgreSQL, orchestration, integration and negative verdict tests. Use the directory printed by the script. Compare `.timing.attempts`, `.timing.promptBytes` and `.Events`. Only the private project supplies helper gates. No production gate was removed or delegated to a writer.

| Private delivery | Starts | Prompts | Input bytes | Peer commands | Part captures + gates | Combined gates | Other Go tests | Wall seconds |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| One author, control | 4 | 5 | 48,477 | 62 | 0 | 1 | 8 | 42.73 |
| Two authors, before | 7 | 8 | 88,238 | 66 | 4 + 2 | 2 | 6 | 34.52 |
| Two authors, after | 5 | 6 | 56,033 | 66 | 4 + 2 | 1 | 6 | 44.10 |
| Bad closing, before | 10 | 11 | 127,490 | 76 | 6 + 3 | 3 | 6 | 39.94 |
| Bad closing, after | 8 | 9 | 95,725 | 76 | 6 + 3 | 2 | 6 | 46.30 |

The two earlier cases ran separately. The last comparison ran three cases concurrently under one 350% CPU limit. Elapsed time cannot establish a speedup. The deterministic participants measure starts and input bytes, with no evidence of actual provider cache hits, cost or model judgment. Each successful path includes a Director, Planner, independent Verifier and one or two Engineers. The Director takes two prompts. A genuine failure adds one triage, a Planner decision and the returning Engineer. No owner intervention or Warden decision was required.

Each two-author attempt checks the individual helper before and after its edit and runs its own gate. The returning author repeats its failing observation on the same base. This remains a reuse opportunity. The original author's proof never repeats. Other Go tests include four recipe runs, a checkout test and one direct reproduction. The one-author control has two additional direct runs. All five trials have 20 recipe discoveries. Four separate observer runs remove each helper, both or neither from the released clone. Only the full pair prints `hello`. These observer runs are outside the delivery counts.

## What waited

The Planner declares a positive `integration_group` local to a single return, with separate `requires` for real start prerequisites. The store resolves the label to the first original Task number, retains it across splits and dependency edits, and rejects circular waits. The old dependency list remains the independent case. The group does not change an Engineer return. The Planner can still assign both repairs to one Engineer when they share proof. That costs less in this example.

The second writer waits for the opening's passing capture, which precedes durable acceptance. The stronger control for that interval is `TestIntegrationGroupRepairsOnePeerAndKeepsTheOther`. With real PostgreSQL and Git and simulated gates, it drives the controller after accepting only T1, integrates unrelated T3, fails the pair, reopens T2, refuses a stale retry before another gate, integrates unrelated T4 without either repair, then verifies that T1's original commit and T2's correction landed together. A separate conflict control rejects an incomplete candidate. These controls exercise independent work outside the two-writer black-box trace.

The bad closing `llo` passes its local suffix check. Only the combined greeting reveals `helllo`. The Planner reads both contributions through its tools before sending the closing back. A false green, missing author, unaccounted rerun, stale approval or premature publication fails the comparison. This demonstrates the machinery when the Planner chooses the group. Recognizing the need for one in an unfamiliar project remains a judgment to test separately.

## Review and independent work

Fable's first review exposed three missing checks at `1bd3ac80b`. Reproduce with `go test -count=1 -run '^Test(DeliveryPairedTwoVerdict|IntegrationGroupIncompleteCandidateFails|IntegrationGroupConsumerWaitsForCorrection)' ./internal/journeys/suite ./internal/kinds` in the development shell. The old verdict accepted the rejected commit underneath a correction. A consumer could wake the Planner about a lost dependency while its peer was rebuilding. A claim from a failed batch outside the actual candidate could satisfy the membership check in isolation. At `7d94f7d9d` those controls passed. The third is a defensive test of the decision boundary. The normal composer already brings the stranded work back.

Fable also identified the gap between a green capture and an accepted contribution. The fourth private case, `delivery-paired-neighbor`, starts from a green package with genuine failing helper overlays. The authors commit their assertions. The neighbor has its own test and changes a helper unused by the greeting. It lands first. The owner snapshot at that ref movement must show T1 done at integration, T2 still implementing and T3 done. Git ancestry must show that T3's commit and merge hold neither half of the pair. Only then does T2 write. At `1d5dfae86` all 19 neighbor assertions passed. Six starts, seven prompts, 79 commands, 20 discoveries, six helper captures, two helper gates and ten other Go tests. Of those ten, three are package gates on the neighbor commit, its merge and the final joint merge. Removing the group caused a premature gate. Disabling the selection check caused a needless planner turn.

## Corrections across a moved base

A failed candidate combined with a new base has a new Git identity. A later batch built on it could advance a returned contribution because the intermediate merge hid the original failed batch. The batch now records which failed revision it joined. The ordinary case with no join can use the existing revision directly. A write that races with a Planner clearing the candidate cannot restore it. Test `TestIntegrationGroupSentBackUnderAMovedBase` at `0e344c28d` for the failure. The same error occurred with independent work at `2c4c6a1f2`, reproduced by `TestWithdrawnTaskUnderMovedBase` and fixed at `8ff069389`. These are PostgreSQL and Git integration tests with controlled gates.

Fable's follow-up found two timing gaps. At `88c30ee36` the finished correction waiting to integrate still woke the Planner, and a restart after a branch movement lost the notification that the withdrawn contribution had already landed. Both tests pass at `fc6a0f6ea`. Keep the contribution pending through the wait for composition. When the ref already moved, reconcile the checked effect once, notify the Planner and build the correction on that base. An ordinary inherited attempt rechecks the current claims before moving the ref. Git and PostgreSQL still have no common transaction.

**Cutover.** Inventory active failed batches before D1. Older merged candidates can lack the parent record. The older controller cannot decode a newly grouped task's stored dependencies. Preserve the current holds, finish or reconcile in-flight work and plan a forward fix for a rollback across that boundary. No running provider work was altered.

## Integrated verification

At `f70a03899` the paired proof passed 87 Journey assertions across four private deliveries, plus the focused tests above. These are the measurements after the review fixes. The last column reports elapsed scenario time alongside concurrent work.

| Case | Assertions | Starts | Prompts | Input bytes | Peer commands | Part captures + gates | Package gates | Wall seconds |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| One author | 28 | 4 | 5 | 48,560 | 62 | 0 | 1 | 52.81 |
| Two authors | 20 | 5 | 6 | 56,116 | 66 | 4 + 2 | 1 | 55.13 |
| Bad closing | 20 | 8 | 9 | 95,762 | 76 | 6 + 3 | 2 | 58.71 |
| Independent neighbor | 19 | 6 | 7 | 63,888 | 79 | 6 + 2 | 3 | 26.42 |

All four still made 20 discoveries each. The count of package gates in the neighbor case includes its own task and integration. The pair still shares one combined gate.
