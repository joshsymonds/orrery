# Delivering Orrery

Tag the accepted revision and release to the fleet members **online at rollout selection**.
This is the owner's default for Orrery. Explicit scope or holds in the current agreement take
precedence. The [policy](shipping.json) defines available commands. It grants no effects.

## Select the targets and version

Read fleet registration and compare with the [installed roles](helpers/fleet/fleet.json) and
the current nix-config inventory. Record the timestamp, online evidence, required destinations
(`service:HOST`) and excluded offline machines in the audience. An offline member at selection
does not hold the Release open. A later disconnect cannot silently remove an agreed member.
Build workers alone are outside this audience. A normal NixOS switch can pick up the pin even
on a machine excluded from this rollout.

Use the existing version decision or choose the next appropriate unused version when delegated.
Inspect remote main, tag and pin with `published` and the running services with `read host HOST`.
Ultraviolet runs the Shipper bindings. Its dedicated checkout is
`~/.local/state/orrery-shipping/project`. Seed and refresh the queue base there before agreement
with `.orrery/helpers/source/orrery-release --bindings /etc/orrery-shipping/source.json read main`.
Check for newer Releases, concurrent work and holds on resumption.

## Publish and roll out

Use [guarded transitions](../docs/delivery/guarded-operations.md). Check each effect against
the Design's grants. Keep contributor worktrees intact. Preserve [local checks](../CONTRIBUTING.md)
and existing evidence where applicable. A changed assembly or signed integration commit needs
acceptance of that exact revision. Identify [schema cutovers](../internal/store/postgres/README.md#cut-over-to-a-new-schema)
before publishing. They require separate handling.

1. [Source](../docs/delivery/orrery-source.md) uses `source TITLE REASON` for the atomic signed
   main and tag publication. Expect the current main and an absent tag. Both must read back as
   the accepted revision. Check the tag signature and peeled commit. Hosted CI follows the push
   in parallel. **Do not wait for hosted CI to deploy.** Investigate failures.
2. Use `pin` for the signed update of only the Orrery input and lock in nix-config. Check
   `published pin` and the exact remote configuration commit. Use that full commit in the
   configuration flake reference CONFIG on every host. Keep the exposure warning if stopped.
3. [Fleet](../docs/delivery/orrery-fleet.md) uses `distribute CONFIG` for one package through the
   household Attic cache. Verify its embedded revision and NAR hash. Use the package receipt for
   the [owner's plan](helpers/fleet/site.md). Each machine realizes its system, checks its diff
   and dry-activates. Do not repeat the test suite on each host.
4. Use `switch ROLLOUT CONFIG` in online order, Vermissian, Gnomon, Ultraviolet. Each later
   host names each earlier one with `--after HOST`. Use the first online workstation as canary,
   builder and independent `--watch HOST` for the controller. Attach `told HOST` on the controller
   operation. Check `read host HOST` and `healthy ROLLOUT HOST --adopt CONFIG` with the same
   predecessors. A missing independent route requires operator attention before self-replacement.

## Assurance and recovery

The [probes](../docs/delivery/orrery-probes.md) check the old controller with the new canary,
service executables, registration, durable remote execution and retrieval. Snapshot live sessions,
work and store before replacing the controller. Check continuity, original results, controller,
node, serve and gateway after it returns. Confirm each online target's system and running revision.
Publication, healthy rollout and Director fulfillment have distinct evidence.

After an interrupted write, inspect refs, the profile, service executables and the supervisor's
operation ID first. Recover the existing operation. Never reissue a tag or blindly repeat a switch.
Read the [watch record and independent inbox](helpers/fleet/site.md) even during a controller
outage. Stop promotion on failed evidence. Preserve receipts and previous closures. Restoration,
reversing a pin or a storage change needs its own authority.
