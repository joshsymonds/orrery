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
Both hosts have the Scheduling package at
`/nix/store/kbc59dv2ghgiwpzb8s7q9ghdpm1f1c7z-orrery-joint` (called `$previous` below).
The combined release adds session placement to the controller schema. The previous helper
would create a database without that table and with a different schema digest.
Preserve any separately staged d6d865ef3a and 65274d790 roots. If a different package is installed,
stop and return both inventories for a revised reversal plan and independent inspection.

| Path in standing | Before | After |
|---|---|---|
| orrery-fleet | Link to `$previous/bin/orrery-fleet`, 3fa5cedea5950aa8127191ec6ae05fd615e6226a131bc90a3f49fe449bb84951 | Link to `$out/bin/orrery-fleet`, a4c26ec2fa3f411442ad9a83b1cb65da842e697816fc83239f2e8db01ecbde8e |
| orrery-joint | Link to `$previous/bin/orrery-joint`, 82ffa69ff0f6ee415d761f13ae962f43691812bc35d44a632a013f0fb9df65cd | Link to `$out/bin/orrery-joint`, 83ecd4606c82bc35aa78741a8e97ce5cad8e286b97ac4f3bedfe25e15c6dd917 |
| fleet.json | f0506079201bdff6662ef0a2f067277b43cb7907ff9280a66ce6f4fa85245cb6 | unchanged |
| orrery-site | 02da6861bb4db8d8aa2ee97e3f626cc61b9ac55a4a171ff20949cbdcb7d2a113 | unchanged |
| orrery-probe | d24a7338bd4538ccceb6641bbc076490e8d182b061149f9ce065bcac1adafee3 | unchanged |
| orrery-probe.py | b59c08009f6a38abede7eefcdb528c6b22265f9c6986bf5de5fab28afc89519e | unchanged |
| nix | 0ff82f014ca7f29681e8d4037422042bd0824b67e146cbf43615a822436a8dcd | unchanged |

All owner/group pairs are root/root. Keep fleet.json 0644, store executables 0555 and unchanged scripts
0755. Preserve existing symlinks under /etc and the current guard configuration. Stage both new
links and replace each atomically while quiescent. Verify both hosts before use. To reverse helper
preparation before use, verify quiescence, restore both saved links and verify all prior identities.
If a transition has begun, preserve both sets and the journals and follow
[operation recovery](../../../docs/delivery/orrery-fleet.md#coordinated-protocol-and-schema-change).

## Reproduce and check

From the reviewed signed tree on Vermissian, confirm its revision and signature against the Review receipt.
Use a private staging directory outside the tree. Do not upload through a build hook.

```sh
git verify-commit HEAD
out=$(nix-build --option post-build-hook '' --no-out-link .orrery/helpers/fleet/joint.nix)
test "$out" = /nix/store/xhh682q9b8lln91y53lid84g9qzzfylj-orrery-joint
nix-store --query --hash "$out"
nix-hash --type sha256 --base32 "$out"
nix-store --query --requisites "$out" | LC_ALL=C sort | sha256sum
readlink "$out/bin/orrery-fleet"
sha256sum "$out"/bin/*
TMPDIR=/tmp scripts/in-devenv -c ".orrery/helpers/fleet/exercise-joint $out/bin"
```

Expect NAR hash `sha256:0b2wjjvci5cms645d1gihi4ckb7rcy3fd6k89dcjvj4y1n5hs2x6`.
The sorted closure path list has SHA-256 `760a0f48733e3a6fa59d8948c6bc0dcf7c3fddc40e3b1defdefac3f28e0893dc`.
The fleet link resolves to `/nix/store/4claq4g256z5iqn5k2x3g9h0j3r4fqq0-orrery-fleet/libexec/orrery-fleet`.
Keep the verified closure rooted on both hosts via the existing approved maintenance route.
The wrapper pins the probe and schema sources at
`/nix/store/hcbyr7sixdcpkrj8qpfd9wx6zpsdzk3l-source`. Check their inputs against the final assembly,
including changes.sql, baseline.sql, roles.sql, protocol and the service layout. The additive storage CPU
sample keeps protocol v8 with fingerprint
`84c79a00b2c7d7732fc9585f319e4ff8c2cd6f3a5bf37dc2237939b7ff0ccd4e`. Rebuild and review again
if they diverge. Verify the existing guard bindings on both hosts against the fleet.json hash above.
The combined controller expects schema version 1 with digest
`83fc1fa0cd821eeeabcb1a7f9f2faee27fb8860088e1cf1e8f45a1d86118166a`.

After installation compare all paths and identities again. On each host rehash the actual output directory
with `nix-hash` as above and check the fleet binary separately through the link. Verify the final package
NAR directly on each selected host as well as its revision, service bindings, wire and schema. On Vermissian repeat the unprivileged exercise
with `/etc/orrery-shipping` as the argument. It checks both hashes, runs the bundled Python sources in a
private copy, runs real disposable PostgreSQL, and substitutes only the verified executable path into the
existing two-host simulator. The simulator supplies its own systemd, Nix, SSH and permission answers.
No Shipper participates. The process replacement, wrong-copy, writer denial, handback, post-commit refusal,
watch and success cases must pass. A stalled serving image read must leave enough permit time for handback. Include failed second reservation, lost reply, failed snapshot,
missing cancellation proof, lost watch during copy, hold inside the stop loop, interrupted restart on
both sides of selection, denied return, premature predecessor and joint alert checks. Require executor
loss with temporary PostgreSQL gone immediately before and after the writes marker. Confirm return to
the unchanged source before it, and only a reverified forward selection afterward. A changed copy,
occupied endpoint or lost service fence must stop recovery. This establishes
component behavior. Verify both hosts' actual helper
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
