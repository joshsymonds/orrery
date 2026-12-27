# Fleet operator setup

The [policy](../../shipping.json) uses the agreed copies of the adapters. Install the privileged
helper from a separately approved revision. The initial binary comes from v0.99.0. Follow the
[fleet installation](../../../docs/delivery/orrery-fleet.md#installing-it) on every target.
Keep the same store path and garbage collector root. Use an absolute store interpreter for the
installed Python scripts so the transient system services need no shell profile.

Run the following from the approved tree into a private staging directory. BUILDER is the first
online workstation in rollout order. FLEET is the store path built using default.nix.

```sh
.orrery/helpers/fleet/orrery-site render "$STAGING" "$FLEET/libexec/orrery-fleet" "$BUILDER"
```

Install fleet.json, orrery-site and scripts/delivery/probes/orrery-probe under
`/etc/orrery-shipping` as root on each participating host. On Ultraviolet install rollout.json and
the separately approved [source.json](../../../docs/delivery/orrery-source.md#bindings) there too.
Use the two project remotes, main, input orrery and the owner's approved signing fingerprints.
No keys belong in these files. Keep the user's `~/.local/state/orrery-shipping/records` directory
private. Re-render when the builder changes. Smoke test with the read binding on each host.

After distribution, render from the approved inventory using the package receipt and the frozen
online audience in rollout order. For example, with Gnomon offline, use

```sh
.orrery/helpers/fleet/orrery-site plan "$STAGING" "$ROLLOUT" "$REVISION" "$PACKAGE" "$NAR_HASH" vermissian ultraviolet
```

Stage that plan.json as a root-owned file in the same /etc directory on each selected host.
Only the matching package, order and rollout can pass the host check. Keep it stable through
recovery and remove it when settled. A plan alone grants no effect. If no workstation can watch,
use the existing operator-supervised process with the owner's approval.

On the watch host, `sudo -n "$FLEET/libexec/orrery-fleet" --config /etc/orrery-shipping/fleet.json --host "$BUILDER" watch-status "$WATCH"`
reads the incident even when Ultraviolet is unavailable. WATCH is the incident ID with slashes
replaced by hyphens. The independent receiver stores one JSON message per ID in the owner's
`~/.local/state/orrery-shipping/inbox`. A test receipt confirms local storage only. It cannot
establish that anyone has seen an alert. Check the controller's operation with the same helper
using `on ultraviolet status "$OPERATION"` and reconcile the watch once connectivity returns.
