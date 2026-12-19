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
