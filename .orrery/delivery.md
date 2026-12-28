# Delivering Orrery

Tag the accepted revision and release to the fleet members **online at rollout selection**.
Use this procedure when the owner's instruction calls for that outcome. Read the agreement,
current delivery mandate, exclusions and holds first. This guide grants nothing. Choose commands
for the actual site and adapt them to the evidence. The [policy](shipping.json) coordinates
assembly and hosted checks. No command registration is needed.

## Select the targets and version

Read fleet registration and compare with the [installed roles](helpers/fleet/fleet.json) and
the current nix-config inventory. Record the timestamp, online evidence, required destinations
(`service:HOST`) and excluded offline machines in the audience. An offline member at selection
does not hold the Release open. A later disconnect cannot silently remove an agreed member.
Build workers alone are outside this audience. A normal NixOS switch can pick up the pin even
on a machine excluded from this rollout.

Use the existing version decision or choose the next appropriate unused version when delegated.
Inspect remote main, tag and pin and the running services on each target. Run durable
`capture` commands with operational access on the permitted host. Each starts with a fresh
accepted checkout. Keep operation state outside it. Ultraviolet's dedicated checkout is
`~/.local/state/orrery-shipping/project`. Seed and refresh the queue base there before agreement
with `.orrery/helpers/source/orrery-release --bindings /etc/orrery-shipping/source.json read main`.
Check for newer Releases, concurrent work and holds on resumption.

## Publish and roll out

Keep contributor worktrees intact. Preserve [local checks](../CONTRIBUTING.md)
and existing evidence where applicable. A changed assembly or signed integration commit needs
acceptance of that exact revision. Identify [schema cutovers](../internal/store/postgres/README.md#cut-over-to-a-new-schema)
before publishing. For the combined v7 to v8 and scheduling schema change, stop before publication unless the
[standing coordinated executor and recovery capabilities](../docs/delivery/orrery-fleet.md#coordinated-protocol-and-schema-change)
are established. The ordinary sequence below cannot promote that pair.

1. Inspect the [source helper](../docs/delivery/orrery-source.md) or use the site's signing
   tools directly. Publish the accepted signed commit and tag atomically with the expected
   current main and absent tag. Independently verify main, tag signature and peeled revision.
   Confirm that observation without a destination to start hosted checks. **Do not wait for
   hosted CI to deploy.** Investigate failures.
2. Sign and push the change to only the Orrery input and lock in nix-config. Read back the exact
   remote configuration commit. Use its full ID in the flake reference across hosts. Preserve
   the exposure warning if stopped.
3. Choose the first online workstation as builder, canary and independent watch. Use the
   [fleet supervisor](../docs/delivery/orrery-fleet.md) with the installed site configuration.
   Build and distribute one package through the household Attic cache. Verify its embedded
   revision and NAR hash. Save the [probe inputs](helpers/fleet/site.md) with the observed
   membership. Each machine realizes its system, reviews the diff and dry-activates.
4. Prepare and switch in online order, Vermissian, Gnomon, Ultraviolet. Inspect each
   predecessor before continuing. Use stable operation IDs, the mandate ID and a short expiry
   for the supervisor's permit. Arm and verify the independent watch before the controller
   switch. Stop if there is no independent route. The site supervisor survives controller
   replacement. On reconnect read its status, watch, probe records and actual services with
   separate readbacks. Confirm each destination with its supporting Observation.

## Assurance and recovery

The [probes](../docs/delivery/orrery-probes.md) check the old controller with the new canary,
service executables, registration, durable remote execution and retrieval. Snapshot live sessions,
work and store before replacing the controller. Check continuity, original results, controller,
node, serve and gateway after it returns. Confirm each online target's system and running revision.
Publication, healthy rollout and Director fulfillment have distinct evidence.

After an interrupted write, inspect refs, the profile, service executables and the supervisor's
operation ID first. Recover the existing operation. Never reissue a tag or blindly repeat a switch.
Read the [watch record and independent inbox](helpers/fleet/site.md) even during a controller
outage. Stop promotion on failed evidence. Preserve receipts and previous closures. Restore or reverse a pin only within the owner's mandate and the actual host permissions.
