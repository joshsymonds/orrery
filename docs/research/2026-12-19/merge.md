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
