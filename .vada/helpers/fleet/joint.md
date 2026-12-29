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

**The protocol 9 package below is for isolated rehearsal. Keep production activation on hold.**
Its new paths and database identities require a separately verified migration. A version 8 holder
checks the original lock file while running. Moving the directory can kill its child. Inventory
sessions and require a quiescent source before changing any state. Do not use the new helper to
fence or roll back an earlier installation. Its service names, RPC paths and database differ.

On each host capture the actual previous inventory, exact links, roots, owners, modes and hashes
under independent review before installing anything. Stop on missing evidence or drift. Preserve
all existing roots, receipts, journals, source settings, receiver, probes and backups through
verification. Historical package paths and hashes belong to their signed revisions only.

The candidate root is `/persist/etc/vada-shipping/standing`. For an isolated replica,
`/etc/vada-shipping` resolves to the same files. Verify every input and guard against the
approved site manifest. The following hashes identify the build inputs and outputs.
Site rendering changes fleet.json. Verify the rendered file independently.

| File | SHA-256 |
|---|---|
| vada-fleet | `ead698b809c9248eb2eb2aca63c25df0ce87d7ccfc074f4c9cd209ca71708dd3` |
| vada-joint | `852848a3fc7c7e544ff3f9e5b41d6a651e121bb538c82d9b5a6c456c2b233bee` |
| fleet.json source | `fcaa45fd271758fd33d97089473c7fe8d00450dfa78d361d73180bfca792934a` |
| vada-site | `9baadb07ca28304dda5acdd85aad046f19aa28a85c8167c9b11beae29b8e9506` |
| nix | `0ff82f014ca7f29681e8d4037422042bd0824b67e146cbf43615a822436a8dcd` |
| vada-probe source | `07ccbb900ea4487dc3b13151a0c8f53382325196005beb28d46b383502919227` |

Require root ownership, configuration mode 0644, store executable mode 0555 and script mode
0755. Preserve unrelated files. Stage replacement links and change them atomically while
quiescent. Verify resolution on both hosts. Before first use restore prior links from the
recorded inventory if necessary. Once a transition begins, preserve all roots and journals and
follow [operation recovery](../../../docs/delivery/vada-fleet.md#coordinated-protocol-and-schema-change).

## Reproduce and check

From the reviewed signed tree on Vermissian, confirm its revision and signature against the Review receipt.
Use a private staging directory outside the tree. Do not upload through a build hook.

```sh
git verify-commit HEAD
out=$(nix-build --option post-build-hook '' --no-out-link .vada/helpers/fleet/joint.nix)
test "$out" = /nix/store/c2ccq41al8jmb8vqp3c02knbv07di8jv-vada-joint
nix-store --query --hash "$out"
nix-hash --type sha256 --base32 "$out"
nix-store --query --requisites "$out" | LC_ALL=C sort | sha256sum
readlink "$out/bin/vada-fleet"
sha256sum "$out"/bin/*
TMPDIR=/tmp scripts/in-devenv -c ".vada/helpers/fleet/exercise-joint $out/bin"
```

Expect NAR hash `sha256:1pv9f0m6vk7bxia7h13yfbv1aq9vsfqsf1b9hs6lx63196pbpjmr`.
The sorted closure path list has SHA-256 `a3e9681e7268161fcc821d9f2036283a437d77a168990d93c79031690672cebb`.
The fleet link resolves to `/nix/store/6j9w7kr8ah3bpygdwjimxjni8gz7k9ns-vada-fleet/libexec/vada-fleet`.
Keep the verified closure rooted on both hosts via the existing approved maintenance route.
The wrapper pins the probe and schema sources at
`/nix/store/rlv2zl02rj1vxavc0bvr4i72843vaipj-source`. Check their inputs against the final assembly,
including changes.sql, baseline.sql, roles.sql, protocol and the service layout. The Vada namespace requires protocol v9 with fingerprint
`0d499534a710f8ac5f8f9e4ace7a7393b2aa91e58d271828a69a7d1b52e0eb5b`. Rebuild and review again
if they diverge. Verify both hosts against the independently reviewed rendered manifest.
The combined controller expects schema version 1 with digest
`30af6353ad511f06feaa3e73f071e270898a94895b031dc7a28750a468a1fff8`.

After installation compare all paths and identities again. On each host rehash the actual output directory
with `nix-hash` as above and check the fleet binary separately through the link. Verify the final package
NAR directly on each selected host as well as its revision, service bindings, wire and schema. On Vermissian repeat the unprivileged exercise
with `/etc/vada-shipping` as the argument. It checks both hashes, runs the bundled Python sources in a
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
