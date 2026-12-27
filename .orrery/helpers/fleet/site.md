# Fleet operator setup

## Standing installation

Use this option only where the host owner delegates fleet activation. Existing installations
keep their configured restrictions. Build the [privileged helper](../../../docs/delivery/orrery-fleet.md#installing-it)
from a trusted revision and retain its store path and garbage collector root. Use an absolute store
interpreter for installed Python scripts. From the trusted tree render once into a private directory.

```sh
.orrery/helpers/fleet/orrery-site standing "$STAGING"
```

Install the resulting fleet.json, orrery-site and scripts/delivery/probes/orrery-probe under
`/etc/orrery-shipping` as root on each host. Keep credentials out of these files. The helper
retains host holds, expected package and preparation checks, live predecessors and the armed
controller watch. The standing site refuses unattended override and automatic restoration.
On Ultraviolet keep the [signing configuration](../../../docs/delivery/orrery-source.md#bindings)
and operational access private. The user manager and SSH access must work without a login.

For the household fleet, keep the existing persistent installation under
`/persist/etc/orrery-shipping` and operation state under `/persist/var/lib/orrery-fleet`.
Use that installation path for the site and probe commands in the rendered configuration and
the installed site's `ETC` constant. Install the [Nix wrapper](nix) there as a root-owned executable
and set `defaults.nix` to `["/persist/etc/orrery-shipping/nix"]`. It evaluates the private
configuration and builds flake outputs as the project user, keeping the supervisor's roots
private. Keep the controller's source configuration reachable at its configured path.
Check the current profile and the observed services before switching.

The Shipper chooses a builder from the online workstations each time. Use the installed
`orrery-fleet --config /etc/orrery-shipping/fleet.json --host HOST` under the site's existing
sudo rules for package, prepare, watch-arm, switch, status and observe. After distribution,
record the expected package identity for the unprivileged continuity probes on Ultraviolet.
For example, with Vermissian offline, the Shipper runs the following as the operating user.

```sh
STATE="$HOME/.local/state/orrery-shipping"
mkdir -p -m 700 "$STATE/records"
/etc/orrery-shipping/orrery-site snapshot "$STATE" "$ROLLOUT" "$REVISION" "$PACKAGE" "$NAR_HASH" gnomon ultraviolet
```

These inputs are keyed by rollout and immutable on repeat. No privileged file changes between
Releases. The launcher sets PATH and XDG_RUNTIME_DIR for the transient process. A passing
controller health check starts an independent user unit keyed by operation to follow the original
results. Inspect the result record and any loss alert. A healthy service alone cannot prove
that work survived.

## Legacy installation with a staged plan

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

## Recovery for either installation

On the watch host, `sudo -n "$FLEET/libexec/orrery-fleet" --config /etc/orrery-shipping/fleet.json --host "$BUILDER" watch-status "$WATCH"`
reads the incident even when Ultraviolet is unavailable. WATCH is the incident ID with slashes
replaced by hyphens. The independent receiver stores one JSON message per ID in the owner's
`~/.local/state/orrery-shipping/inbox`. A test receipt confirms local storage only. It cannot
establish that anyone has seen an alert. Check the controller's operation with the same helper
using `on ultraviolet status "$OPERATION"` and reconcile the watch once connectivity returns.
