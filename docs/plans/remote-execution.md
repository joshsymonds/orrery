# Moving one verification to a registered worker

Proposed delivery 3. See [command accounting](command-accounting.md) and [verification sharing](verification-work.md). This is a plan only. The archived recovery tree at `3093c4713` is a source of individual implementations and tests. Do not merge the tree.

## First production milestone

A member requests one explicitly portable Orrery check. Warden sees the eligible registered routes, estimated compute and transfer costs, and current pressure. If Warden chooses another fixed worker, the caller follows the original command ID through one remote execution and gets verified output and exit status. A local-only command stays local. The controller never becomes a worker.

## Delivery sequence

1. Inventory released fleettransport source, toolchain, sandbox, supervisor, receipt and collection code. Trace the production daemon and worker entry points. Prove the local path first with a synthetic external transport. Add one portable declaration using the generic interface. Every other command retains its existing placement.
2. Resolve an immutable source snapshot, required base and explicit edits, executable, declared environment, locked dependencies, platform and permitted outputs before transfer. Compute the expected closure from trusted inputs. Transfer missing closure objects only, verify their hashes at destination, and run offline without ambient credentials, host store access or new reach. Refuse undeclared inputs and private or game material.
3. Bind Warden's grant to the authenticated worker incarnation, attempt and input identity. Revalidate on reconnect. Use the existing authorized channel, a private workspace and a measured execution scope. Keep the original caller asleep through deferral. No silent move to another worker on refusal or loss.
4. Stream bounded output and import only permitted reports after checking hashes and provenance. Persist receipt and cleanup state. Reconcile a lost acknowledgement with the worker before considering another launch. Reject late results and duplicate effects. Return unresolved work to Warden for a decision.

## Tests and rollout

Use fake endpoints first. Cover corrupted closure, changed identity, denied route, stale grant, duplicate delivery, restart during upload, loss after launch, missing report and cleanup failure. Compare a local and remote disposable check on the same inputs with independent destination observations. Demonstrate an actual second submission transfers fewer bytes. Verify ordinary checks still work with the portable route withdrawn. Drain already granted work and reconcile uncertain attempts before rollback.

Ship only the first verified fixed-worker route. More projects, spot capacity, paid resources, interruption exercises, new trust or permissions require separate decisions. No forced Warden choice counts as proof.
