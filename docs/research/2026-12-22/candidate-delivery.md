# Candidate delivery through private publication

22 December 2026 · [Plan](../../plans/delivery-core.md) · [Decision](../../decisions/0015-candidate-delivery.md) · [Prior comparison](evidence-reuse.md)

Revision `35a02656c` ran on Vermissian with PostgreSQL, private projects and destinations, real controller and member processes, and scripted model peers. The 41 selected scenarios passed together. The earlier four-start greeting is documented in [the one-controller comparison](../2026-12-19/one-controller.md).

## What changed

* **A new Change.** The owner accepts the Plan. The Director assigns one Engineer. The Engineer receives the baseline, implements and hands off. A fresh independent reviewer checks the assembled result. The Director resumes to verify the published combination. Three model processes serve four turns.
* **Existing work.** A real side branch precedes the Design. Verify that the mandatory integrated gate covers the assignment and the original commit passes ancestry, checkout, ownership and test protection. The reviewer checks the assembled result, the Director checks publication, and the observer verifies the original commit is in the published history with the same tree. This case needs two model processes. The comparison at the original base is reconstructed.
* **Corrections.** A confirmed defect goes to the responsible Engineer with its evidence. The CLI specialist remains required in `blueprint-correction`. The held-out interface mismatch blocks publication despite green tests. The stalled-work cases force failed repairs. They distinguish an unchanged retry from an explicitly requested new measurement.
* **Remaining cost.** The greeting still has three direct Go test calls, four from proof recipes, one gate and one checkout check. The mixed fixture retains its own explicit task policy. It still spends 15 verifier starts, 38 discoveries and 21 Go test calls. Introducing direct assignments has not removed those costs. Do not extrapolate the greeting to that policy.

## Observations

Each row describes a single concurrent run. A passing refusal case means the expected stop was observed. Starts are recorded model processes including interrupted attempts. Prompt size sums bytes across all turns. Elapsed seconds include setup and teardown. No paid model latency or cache savings can be inferred. Discoveries are recipe enumerations. Go tests include only independently instrumented test commands. A dash means the report has no count for that metric.

| Journey | Starts | Prompt bytes | Discoveries | Go tests | Seconds | Checks |
|---|---:|---:|---:|---:|---:|---:|
| `delivery-proposal` | 3 | 24,429 | 12 | 9 | 21.60 | 27 |
| `delivery-existing` | 2 | 17,496 | 12 | 9 | 18.13 | 28 |
| `blueprint-delivery` | 3 | 28,399 | 12 | 9 | 20.18 | 27 |
| `blueprint-mismatch` | 3 | 26,416 | 4 | — | 18.97 | 10 |
| `blueprint-correction` | 7 | 57,129 | — | — | 25.87 | 20 |
| `blueprint-observation` | 3 | 30,693 | — | 9 | 23.21 | 13 |
| `blueprint-restart` | 4 | 46,433 | 14 | 9 | 21.76 | 25 |
| `blueprint-image` | 3 | 28,651 | 12 | 9 | 18.63 | 27 |
| `repair-review` | 8 | 72,128 | — | — | 24.52 | 18 |
| `delivery-mixed` | 18 | 146,473 | 38 | 21 | 39.28 | 15 |
| `delivery-mixed-preservation` | 18 | 146,463 | 38 | 21 | 45.40 | 15 |
| `delivery-mixed-corrected` | 20 | 182,914 | 40 | 21 | 59.26 | 15 |
| `delivery-mixed-skipped` | 7 | 61,065 | 9 | 6 | 31.78 | 10 |
| `delivery-mixed-uncompiled` | 11 | 104,876 | 14 | 8 | 34.72 | 10 |
| `delivery-mixed-control` | 14 | 121,508 | 20 | 11 | 34.74 | 10 |
| `delivery-mixed-zero` | 18 | 151,382 | 26 | 12 | 45.13 | 10 |
| `commission-overlap` | 9 | 105,368 | 32 | 19 | 31.38 | 16 |
| `commission-query` | 4 | 48,160 | 12 | 9 | 20.73 | 16 |
| `fleet-work` | 15 | 9,579 | — | — | 2.05 | 6 |
| `ordinary-move` | 6 | 73,214 | 16 | 12 | 23.90 | 25 |
| `delivery-interruption-effect` | 16 | 9,110 | — | — | 1.66 | 10 |
| `delivery-detour` | 11 | 134,644 | 12 | 31 | 26.36 | 21 |
| `delivery-detour-restart` | 11 | 134,644 | 12 | 31 | 31.69 | 22 |
| `delivery-detour-required` | 11 | 135,498 | 12 | 31 | 50.55 | 22 |
| `delivery-detour-daily-required` | 11 | 135,563 | 12 | 31 | 35.41 | 22 |
| `delivery-detour-long` | 11 | 135,470 | 12 | 31 | 34.25 | 22 |
| `delivery-detour-repairs` | 13 | 148,585 | 12 | 33 | 33.65 | 22 |
| `delivery-sibling` | 13 | 163,924 | 12 | 32 | 35.33 | 24 |
| `delivery-sibling-conflict` | 16 | 217,125 | 12 | 32 | 54.72 | 25 |
| `delivery-stalled` | 11 | 157,595 | — | 13 | 29.92 | 18 |
| `delivery-stalled-all` | 10 | 150,974 | — | 12 | 27.85 | 19 |
| `delivery-stalled-retry` | 17 | 282,812 | — | 13 | 23.93 | 20 |
| `delivery-stalled-remeasure` | 17 | 282,915 | — | 15 | 24.32 | 20 |
| `ordinary-satisfied` | 5 | 78,817 | — | 1 | 9.43 | 9 |
| `witness-direct` | 10 | 89,185 | 22 | 16 | 29.35 | 13 |
| `witness-token` | 10 | 89,185 | 22 | 16 | 28.36 | 13 |
| `witness-forged` | 9 | 90,106 | 8 | 6 | 18.03 | 8 |
| `witness-ambiguous` | 9 | 90,004 | 8 | 6 | 18.55 | 8 |
| `witness-pause` | 8 | 62,865 | 7 | 6 | 17.20 | 8 |
| `witness-split` | 8 | 98,137 | — | — | 12.94 | 7 |
| `ordinary-controls` | 3 | 31,619 | — | 2 | 7.24 | 7 |

## Reproduction

Use the project development shell and a host admitted for the load. For a single scenario run `just journeys delivery-existing` or substitute its name. For the measured selection, the following command reads the case names from this table. Each report retains the event timeline, process identities, checks and costs.

```bash
set -eu
export ORRERY_TEST_PG_TMPDIR=/tmp
export ORRERY_JOURNEY_OUTPUT="$(mktemp -d)"
names="$(awk -F '`' '/^\| `/ {print $2}' docs/research/2026-12-22/candidate-delivery.md)"
pattern="$(printf '%s\n' "$names" | paste -sd '|' -)"
ORRERY_JOURNEY_PROOF=all go test -timeout=20m -parallel=4 -count=1 -v \
  -run "^TestJourneys$/^($pattern)$" ./internal/journeys/suite
for name in $names; do
  jq -e '.Passed and (.Checks | length > 0) and all(.Checks[]; .Pass)' \
    "$ORRERY_JOURNEY_OUTPUT/$name.json" >/dev/null
done
```
