# Delivering Vada

The Shipper chooses how to deliver the accepted revision under the current mandate.
Read the owner’s instructions, Design agreements, exclusions and holds first. This guide
describes the project and grants no authority. The [policy](shipping.json) coordinates
assembly and hosted checks. No command registration is needed.

## Who should receive the release?

For an online fleet release, use live registrations at rollout selection. Compare them
with the [installed services](helpers/fleet/fleet.json) and current nix-config inventory.
These are the machines we know today. Check for changes.

- **Vermissian** is a workstation running the Vada node. It has capacity for builds
  and tests and can monitor the controller independently during replacement.
- **Ultraviolet** runs the controller, PostgreSQL, node, serve and gateway. It also serves
  media. Keep CPU use low and prefer a capable workstation for heavy work. The Shipper
  uses its dedicated checkout at `~/.local/state/vada-shipping/project`.
- **Gnomon** is a workstation running a node. Its lab Electron desktop has a separate
  lifecycle. Leave that desktop alone unless Josh explicitly authorizes replacement.
  Skipping the machine excludes its service and desktop even when it is online.

Apply the owner’s exceptions before planning. Record the selection time, evidence,
required destinations (`service:HOST`) and reasons for exclusions. An excluded machine
needs no preparation, confirmation or recovery plan. A build worker alone is outside
the audience. For a joint release, use one observation and retain each Design’s own
obligations, including any separate private artifacts. An offline machine at selection
does not delay an online fleet release. A later disconnect leaves an agreed delivery owed.
A later NixOS switch can pick up the shared pin even on a skipped machine.

## What has to be true before publishing?

Inspect current main, tags, pin and running predecessors. Refresh the queue base before
agreement on Ultraviolet with the [source helper](../docs/delivery/vada-source.md)
using `.vada/helpers/source/vada-release --bindings /etc/vada-shipping/source.json read main`.
Check for newer releases, work and holds on resumption. Preserve contributor worktrees.
Operational `capture` commands start with fresh accepted checkouts, so keep durable
operation state outside them.

Establish independent acceptance of each source Change. Carry that acceptance through signing and integration.
Inspect merge edits and affected interactions. Run the required checks and targeted tests on the actual revision.
If main moves, integrate again and verify the new result. Keep tested resolutions when their inputs still apply.
Request independent help on a specific risk when needed. Take incompatible requirements to the source Directors.
Preserve [local checks](../CONTRIBUTING.md) and reuse evidence where it still applies.
Choose the rollout order, builder, canary, independent observer and recovery plan from
the selected machines, actual capabilities and compatibility of the revisions.

A new node can demonstrate a rolling upgrade by exchanging real work with the old
controller when their protocols interoperate. When they cannot, plan a coordinated
transition and prove the new services work together. Keep prior results retrievable.
For a [schema cutover](../internal/store/postgres/README.md#cut-over-to-a-new-schema),
establish recovery before publication. Stop the source, prevent competing writes and
verify the complete copy at the serving endpoint before allowing writes. Preserve the
original data. Prove safe return before writes and forward recovery once writes become
possible. The observer and recovery path must survive the controller and Shipper going away.
When a protocol and store identity change together, prove the installed
[coordinated executor and recovery route](../docs/delivery/vada-fleet.md#coordinated-protocol-and-schema-change)
for the selected hosts before publication. A rolling canary requires compatible endpoints.

## What counts as delivery?

Use the agreed version or choose an unused version when delegated. Publish the accepted
signed commit and tag atomically against the expected main and absent tag. Verify remote
main, signature and peeled revision. Immediately run the source helper's `read main` in the dedicated
Ultraviolet checkout, including after a direct push, and verify the queue sees the published revision.
Confirm that observation without a destination to
start hosted checks. **Do not wait for hosted CI to deploy.** Investigate failures.
Sign and push only the Vada input and lock change in nix-config. Read back the exact
remote commit and use its full ID across targets. Report exposure to the pin if interrupted.

The [fleet supervisor](../docs/delivery/vada-fleet.md), household Attic cache and
[site tools](helpers/fleet/site.md) can distribute one verified build and supervise
activation. Verify its revision and NAR hash, review each target’s system diff and
dry activation, and preserve previous closures. Use stable operation IDs and the
mandate’s actual permissions. Verify the independent watch before replacing the controller.

Save a baseline of sessions, work, results and store. Use [probes](../docs/delivery/vada-probes.md)
and live observations to verify each required system, running binaries, registration,
remote execution and retrieval. Check controller, node, serve and gateway continuity
where installed. Confirm each destination with its evidence. Publication, rollout
and Director fulfillment are separate decisions.

After a lost response, check refs, operation status, the [watch and independent inbox](helpers/fleet/site.md),
profiles and running services before acting again. Recover the existing operation.
Stop promotion on failed evidence. Keep receipts and report outstanding effects. Restore
or reverse a pin only within the owner’s mandate and actual host permissions. If an
available tool cannot carry out the plan, choose another authorized means or tell the
Director precisely which outcome remains unproven and what decision or capability is missing.

## Rehearse a conversational upgrade

Before replacing a controller, identify the installed source commit independently.
On a build host with both commits, from the exact proposed source tree, run

```sh
scripts/in-devenv -c 'scripts/delivery/rehearse-upgrade "$1"' rehearsal "$installed_commit"
```

Set `installed_commit` to the verified full predecessor ID. If the host has sufficient
tmpfs space and memory, set `VADA_TEST_PG_TMPDIR=/dev/shm` for the disposable cluster.
The script builds the predecessor from a Git archive. The integration suite builds
the replacement from the checkout. Run it with a clean tree. The two builds must
be able to open the same test store. A schema change needs its own cutover rehearsal.

In `TestConversationAfterUpgrade` scripted peers use real sessions, a private database
and a local bare Git remote. The predecessor's generation-specific mandate covers
the bootstrap installation only. The Shipper uses the advertised MCP `run_command`
tool for installation, publication and readback. Look for the running binary checks, an
acceptance-only Design with no Release, and a second Design that publishes with
one owner message. After interruption the same push request must recover its receipt,
the target must still be owed, and the installed command must run from the reviewed
commit before confirmation. Keep the test output with the two source IDs.

After rollout, repeat the journey on the published source in isolation. Compare the
running fleet separately using the probes above. On desktop and phone, open the
existing conversations for a disposable project. Check that Shipper and Scheduler
can explain the same decisions across clients, and that the Director shows the
publication audience and outstanding work after reconnect. Keep production projects,
credentials and destinations out of this smoke test. Record which clients actually
reconnected and which outcomes remain unobserved. The rehearsal needs no further
Vada release.
