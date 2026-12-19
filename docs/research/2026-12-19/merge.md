# Phase 3 merge and cutover evidence

19 December 2026 · [Readiness plan](../../plans/readiness.md) · [Delivery decision](../../decisions/0010-delivery-replacement.md) · [Earlier measurements](readiness.md)

## Merge boundary

At `e4527e933` the replacement branch had 131 commits beyond the common base. The one new commit on main, `3f6461d7f`, adds selection of a fleet host when starting a session. Integration `e73ba4ab7` retains that change. No file was changed on both sides. The merge includes shared controller, storage, proof and project policy changes, so the untagged build needs its own checks.

## Can the new controller run Orrery’s policy?

At `e73ba4ab7` the ordinary greeting passed the policy check. Keeping its simple verifier test and substituting the project’s own [proofs](../../../.orrery/proofs.toml) and [stage policy](../../../.orrery/proof-stages.toml) made the same check fail before commissioning. Both files parsed successfully. There were 69 obligations and 16 stage bindings. The private path supports only one release and one fulfillment binding, both covering claims and checks. The first task gate alone is outside that set. A requirement that needs an artifact or a separate judge is also unsupported.

To reproduce, run this from the repository root in the development shell. The [probe](ordinary-policy.go.txt) runs as an extra test through a Go overlay. It leaves the checkout untouched. A nonzero result at the last assertion means the project is incompatible. A green result establishes only that the agreement can enter the path.

```sh
(
  set -eu
  overlay=$(mktemp)
  trap 'rm -f "$overlay"' EXIT
  jq -n --arg file "$PWD/internal/enginehost/ordinary_cutover_probe_test.go" \
    --arg src "$PWD/docs/research/2026-12-19/ordinary-policy.go.txt" \
    '{Replace: {($file): $src}}' > "$overlay"
  ORRERY_PRIVATE_DELIVERY=ordinary-v1 go test -overlay="$overlay" -count=1 -v \
    -tags=orrery_private_delivery -run '^TestOrreryCutoverProbe$' ./internal/enginehost
)
```

The [activation switch](../../../internal/ordinary/experiment.go) applies to the daemon and its restarts. A standard binary cannot select it through an environment variable. Changing that default would also change the planner’s return format and the handling of work already in flight. The [owner’s reset decision](../../decisions/0010-delivery-replacement.md#cutover-update--19-december-2026) allows retiring affected work and replacing storage. This test loads reviewed files directly into a fresh fixture. Discarding old records cannot resolve a missing stage. Exercise the real policy through commissioned work and recover an interrupted delivery before relying on the switch.

## What changed in the six Journeys

At `3c2720a1f` the [comparison](merge-runs.csv) passed all 157 checks. The six worlds ran in 40 seconds on Vermissian including the shared build, excluding the earlier unit tests. Run `scripts/test-journeys prove private-delivery` in a clean development checkout. The [per-role measurements](merge-roles.csv) separate starts, prompts and command replies. Each case had one acceptance and no subsequent owner intervention. The failed merge case requires a safe stop and handoff.

| Case | Starts / prompts | Prompt bytes | Commands | Gates | Discoveries / runs |
|---|---:|---:|---:|---:|---:|
| Stable | 4 / 5 | 72,027 | 62 | 1 | 20 / 4 |
| Specialist | 5 / 6 | 83,430 | 67 | 4 | 20 / 4 |
| One competing push | 6 / 7 | 101,076 | 91 | 2 | 28 / 6 |
| Failing merge | 5 / 6 | 77,559 | 43 | 2 | 8 / 2 |
| Two competing pushes | 8 / 9 | 129,992 | 120 | 3 | 36 / 8 |
| Interrupted reviewer | 5 / 6 | 94,906 | 62 | 1 | 22 / 4 |

* **Planner.** The first private planning turn omits recovery instructions when the Change is new. Stable input fell from 57,798 to 43,164 bytes. A recovery turn still receives the full role. The [earlier stable comparison](readiness.md) used 86,443 prompt bytes overall.
* **Director.** The same three assessment pages shrank from 38,158 to 28,556 bytes. The typed record and related keys now supply the request and citations once. The Director still reads the pinned evidence before answering. Total Director command replies fell from 85,340 to 75,742 bytes.
* **Discovery.** Immediate mandatory selection and reservation share an inventory. Stable delivery still has four measurements. Each discovers inputs at inventory, launch and before and after judgment. Two publication inspections each check two sources. That accounts for 20 discoveries. Each additional clean merge adds two measurements and eight discoveries. The interrupted reviewer checks two inputs again. Drift outside the inventory key may first surface at launch. A reservation conveys no passing result.
* **Specialist.** The specialist still reviews both gates and the base cost against the project’s assertions. For a matching candidate the integrated reviewer receives the prior step and verdict and keeps its five core duties. Its prompt shrank from 32,619 to 23,157 bytes. A different merge requires its own gate evidence. A second private push invalidated the first merge under review. Both destination histories excluded the stale merge and both neighboring changes survived.

The comparison uses scripted peers and fixture admission. It establishes no provider price, cache rate or Warden cost. Two competing Git pushes exercise review invalidation. [Representative readiness](../../plans/readiness.md#what-counts-as-ready) also requires independent Changes sharing an interface, a publication interruption, a query under load and per-member rollout evidence.

## Where dispatch spent its queries

Adding 128 served deliveries to one outstanding question raised the number of statements in a single dispatch read from 17 to 1,425. After the [PostgreSQL change](../../../internal/store/queries.sql), the same read issued three statements on both populations. The queries resolve the current conversation and exclude its receipts before returning results. In the larger case the store now receives one attention row and one candidate for the relevant turn-end write instead of 129 of each. The transaction still checks authority and current delivery state.

[The regression](../../../internal/store/deliveryattention_test.go) also checks the working Director, standalone routing and held Change receipts. A [separate measurement](../../../internal/store/deliveryattention_measure_test.go) uses 1,024 unrelated deliveries, two sessions and 3,073 receipts after marking the target. At `bbc52522c`, the read used a transaction and three selects. An unread question required one turn-end select and zero writes. Rearming a served question used one select and a write transaction. The actual plans still scanned history and probed the latest conversation per candidate. Statement count measures database round trips only. A representative application query under concurrent fleet load remains outstanding.

```sh
ORRERY_PRIVATE_DELIVERY=ordinary-v1 go test -count=1 -v -tags=measure,orrery_private_delivery \
  -run '^TestMeasureDeliveryAttention$' ./internal/store
```

## Independent review and corrections

Fable reviewed the combined branch at `e73ba4ab7`. The assembled normal integrator schema matched all 3,393 bytes from main at `3f6461d7f`. The controller’s PostgreSQL baseline and change files were unchanged. The replacement ledger’s new schema is a test fixture. The normal controller passed the `delivery-proof-restart` Journey on `0f4ec58cc`, including interruption after capture and combined fulfillment.

* An older green receipt remained eligible when a newer run failed or timed out on the same candidate. The controller now takes the latest matching execution before judging whether it passed.
* A blocked notification write held the fulfillment desk lock across unrelated contracts. Other contracts can now read and answer while the write waits. A concurrent authority check can withdraw a stale answer. The shutdown test separately retains an accepted answer when the check was interrupted.
* Changes to the build, proof, planner and session host could evade private checks. The changed gate now runs focused tagged tests for those paths, including the engine host, builder and integration logic. Two test fixtures that copied live mutexes were corrected when the wider vet checks found them.
* The independent release reviewer still judges the integrated result. The Director judges the combined delivered promises. The two roles have distinct evidence and decisions. Real provider quality, caching, deployment and cost remain unmeasured here.

Fable then reviewed the database, reservation and Director changes separately from the final review of the planner, specialist, recovery and test selection. The last review caught a missing test selector. The Journey pack now requires passing desk and release brief tests. The specialist tests reproduced three defects before the fix in `c2da5b2fb`.

* A stale, failed or unidentified specialist could reach the model if supplied in the brief. The host now validates each credited step before starting review.
* Both decisions in a two-claim review lost the specialist attribution. Each now records the duty and step. The reviewer receives guidance about the prior decision and gate evidence when present.
* A composition binding could stand in for missing gate output. The specialist now needs the kept result. The tagged interpreter test compares its input with the release reviewer’s evidence and rejects a failed integration. A `take_main` revision without a passing integration still cannot provide this witness. The current private policy excludes that path.

The follow-up review also identified limits on reuse and dispatch. The SQL joins can leave a delivery with no resolvable session invisible. Drift outside a reservation’s key can leave a stale reservation when launch refuses it. The launch test demonstrates refusal. It does not prove subsequent cleanup under a changing toolchain. Neither case justifies accepting missing proof.

## Verification at integration

The first repository gate stopped at lint. After corrections, `just check-changed 3f6461d7f` at `e342370dc` ran 151 packages with the race detector. Five packages exceeded twice their recorded CPU baseline. The advisory measures test processes and their children, separately from delivery wall time. Attribution to individual changes needs a matched comparison.

| Package | CPU seconds | Baseline |
|---|---:|---:|
| `cmd/orrery` | 77 | 15 |
| `cmd/orreryd` | 690 | 49 |
| `internal/journeys/project` | 19 | 8 |
| `internal/planner` | 23 | 11 |
| `internal/stepmcp` | 62 | 28 |

The full gate passed in 525 seconds, including lint, SQL generation comparison, 49 PostgreSQL tests, the tagged units and both test selection self-tests. After the final specialist corrections, targeted race tests on the default build and tagged lint on the three affected packages passed. A broad local selector initially ran two default review tests with private delivery enabled. Both expected a separate review step. They passed in default mode, and the tagged specialist test passed with the private controller selected. The repository selector already separates these modes.
