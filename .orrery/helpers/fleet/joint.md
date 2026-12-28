# Standing pair maintenance

Only the designated site operator may install this helper after independent review of its exact signed
revision. Keep the release on hold. No service restart, rollout, database change, grant or hold change is part
of installation. Never replace a helper during an outstanding operation, prepare, watch or recovery. Confirm
existing sudo rules work for the installed helper and its store path and both directions of the existing
project SSH route. Stop and report missing access. Keep the original controls.

## Manifest for each host

Vermissian runs the node and independent watch. Ultraviolet runs the separate coordinator and PostgreSQL
service. Both need identical helpers for cross-host receipt reads. The manifest applies separately to those
two hosts only. This does not select a release audience. Return to the Director if other hosts need preparation.

The root-owned directory is `/persist/etc/orrery-shipping/standing`. Existing links under
`/etc/orrery-shipping` point to the same names there. Compare links, owner, group, modes and SHA-256 on
each machine before preparation and again immediately before installation. Refuse drift or any unexpected
existing joint helper. Preserve the directory, roots, receipts, operation state and backups. Keep the old
closure rooted. Preserve all other files including source.json, rollout.json, the receiver, probes and Nix wrapper.

| Path in standing | Before | After |
|---|---|---|
| orrery-fleet | Link to `/nix/store/zmv4ddca0r3w4wz70x8wfl6bpis7psw3-orrery-fleet/libexec/orrery-fleet`, e99a55789eef861e86a89187b08c406764d86727f427ca71d9eae8656775ddb0 | Link to `$out/bin/orrery-fleet`, 8f568c43f6c1c722760c41365138592432875cfe0ccfad054be445469a4e6bbc |
| orrery-joint | Absent in both directories | Link to `$out/bin/orrery-joint`, 3d7f3c267747086490d84ce8907da073bde6dcd21d2192cf6488d7f8e7b1157b |
| fleet.json | 2fa7742fd6867de8d6e614f674bb26201fcb45e370b8317f02f3db9066a4154c | f0506079201bdff6662ef0a2f067277b43cb7907ff9280a66ce6f4fa85245cb6 |
| orrery-site | 02da6861bb4db8d8aa2ee97e3f626cc61b9ac55a4a171ff20949cbdcb7d2a113 | unchanged |
| orrery-probe | d24a7338bd4538ccceb6641bbc076490e8d182b061149f9ce065bcac1adafee3 | unchanged |
| orrery-probe.py | b59c08009f6a38abede7eefcdb528c6b22265f9c6986bf5de5fab28afc89519e | unchanged |
| nix | 0ff82f014ca7f29681e8d4037422042bd0824b67e146cbf43615a822436a8dcd | unchanged |

All owner/group pairs are root/root. Keep fleet.json 0644, store executables 0555 and unchanged scripts
0755. Preserve existing symlinks under /etc and add the matching absolute orrery-joint link there.
Stage the two new links first and activate the config last by atomic replacement. The previous binary
refuses the new config. To reverse helper preparation before use, verify quiescence, restore the saved
config first, restore the old binary link, then remove only the two newly created links. Verify all prior
identities. If a transition has begun, preserve both sets and the journals and follow
[operation recovery](../../../docs/delivery/orrery-fleet.md#coordinated-protocol-and-schema-change).

## Reproduce and check

From the reviewed signed tree on Vermissian, confirm its revision and signature against the Review receipt.
Use a private staging directory outside the tree. Do not upload through a build hook.

```sh
git verify-commit HEAD
out=$(nix-build --option post-build-hook '' --no-out-link .orrery/helpers/fleet/joint.nix)
test "$out" = /nix/store/7sdkfwfj6372igrqwbfiziy6kvz50a3p-orrery-joint
nix-store --query --hash "$out"
sha256sum "$out"/bin/*
TMPDIR=/tmp scripts/in-devenv -c ".orrery/helpers/fleet/exercise-joint $out/bin"
```

Expect NAR hash `sha256:1ywrfj3ilmfx2d5d4jn14x4wf5bb99vc1iz28hn6c4gcxs499y3m`.
Keep the verified closure rooted on both hosts via the existing approved maintenance route.
The wrapper pins the reviewed probe and schema sources. Check their inputs against the final assembly,
including changes.sql, baseline.sql, roles.sql, protocol and the service layout. Rebuild and review again
if they diverge. Render only these additional guard bindings to a private file, then verify the hash above.

```sh
python3 -I - <<'PY' > "$STAGING/fleet.json"
import json
from pathlib import Path
conf = json.loads(Path("/etc/orrery-shipping/fleet.json").read_text())
for host in ["vermissian", "ultraviolet"]:
    conf["hosts"][host]["jointGuard"] = [
        "/run/current-system/sw/bin/runuser", "-u", "joshsymonds", "--",
        "/etc/orrery-shipping/orrery-joint", "guard"]
print(json.dumps(conf, indent=2))
PY
```

After installation compare all paths and identities again. On Vermissian repeat the unprivileged exercise
with `/etc/orrery-shipping` as the argument. It checks both hashes, runs the bundled Python sources in a
private copy, runs real disposable PostgreSQL, and substitutes only the verified executable path into the
existing two-host simulator. The simulator supplies its own systemd, Nix, SSH and permission answers.
No Shipper participates. The process replacement, wrong-copy, writer denial, handback, post-commit refusal,
watch and success cases must pass. This establishes component behavior. Verify both hosts' actual helper
resolution, unattended read access, watch reachability and user manager bindings separately. In an isolated
replica exercise the installed pair with its real guards, unit conditions, independent service, preserved
holders, fixed PGDATA and socket. Verify that a restart cannot bypass the fence. Include the original and
fresh command results, session and outstanding work counts, and successful and interrupted pair proofs.
Never run submit against production as a test.

Return per-host timestamps, signed revision, configuration and artifact digests, permissions, previous and
replacement roots, rollback readiness, exact isolated commands, outcomes, pressure and limitations to the
Director. Report any difference between packaged PostgreSQL 18.6 and the observed 18.7 unit, or between the
isolated bindings and actual services. Keep all unresolved capabilities explicit. Installed evidence, helper
Review and acceptance of the final combined assembly are separate.
