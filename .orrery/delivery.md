# Delivering Orrery

Project guide based on [v0.96.0](https://github.com/joshsymonds/orrery/tree/v0.96.0).
The operator performed this rollout separately from the acceptance-only Shipping Design.
The [current policy](shipping.json) configures asynchronous hosted CI. The built-in file
publisher cannot perform a Git and NixOS rollout. This guide grants no authority.

## Resolve the request

Confirm the accepted revision, requested version and targets from the current agreement and
owner decisions. Compare enrolled Orrery installations with the NixOS inventory in
`nix-config`. Confirm each host's actual role and running revision. Build capacity alone does
not establish an installation target. Record unavailable members. “All” still owes them unless
the owner changes scope. Check for superseding Releases before resuming.

Vermissian was the build host and canary. Ultraviolet hosted the controller, node, serve,
gateway and PostgreSQL. Gnomon was offline and excluded from that rollout. Recheck both roles
and scope for the new request.

## Publish and deploy

- Preserve contributor worktrees. Integrate on the current remote base in an isolated workspace.
  Follow [project checks](../CONTRIBUTING.md) and the current agreement. Match existing evidence
  to its inputs. A changed assembly needs acceptance. Establish any required
  [database cutover](../internal/store/postgres/README.md#cut-over-to-a-new-schema) before proceeding.
- Verify authority for each effect, including Git publication, advancing the separate configuration
  repository and host activation. Check signing and host access on the intended executors.
  Keep privileged bindings separate from Candidate builds. Obtain the version decision when needed.
- Publish the signed integration commit to main and its signed tag together with the expected
  prior main and an unused version. Verify the remote refs, tag object and peeled revision.
  Follow [hosted CI](../scripts/hosted-ci.sh) in parallel. Do not wait for it to deploy.
- In a clean checkout of `nix-config`, change only the Orrery input in `flake.nix` and its lock
  entry. Verify the resolved revision and diff, sign the commit and publish against the expected
  configuration head. Recheck the remote. Stop and assess concurrent changes. If the rollout
  stops after publication, warn which hosts could install the stopped version on a normal
  system switch. Keep the warning until the risk is resolved. Reversing the pin requires
  separate authority and a new forward commit.
- [`orrery-source`](../docs/delivery/orrery-source.md) prepares, publishes and reads back these source, pin and
  reversal steps, and `orrery-release` beside it lets a Release's guarded operations call it. No approved binding runs
  them yet, and the current policy does not name them.
- Build or reuse the production package on Vermissian. Verify `orrery version`, store path and
  hash. Distribute via Attic. Check the corresponding package on each host, realize its own
  system closure, retain the old closure, compare changes and dry-activate before switching.
  Avoid repeating the suite per machine.
- Exercise the canary with the old controller before replacing Ultraviolet. Check current system,
  profile, service process executables and node registration. Exercise authorized remaining targets
  according to their roles. Preserve a recovery path independent of the controller during its switch.
- [`orrery-fleet`](../docs/delivery/orrery-fleet.md) does these steps with receipts and an independent watch, and
  `orrery-rollout` beside its inventory lets guarded operations call it. It has not
  run on a real host, and `fleet.json` refuses every switch until its authority and probes are bound.

## Evidence and recovery

Record live sessions and outstanding work before switching. Verify the controller's services
and store compatibility. Confirm the same sessions resume and original results remain
retrievable without repeating work. Distinguish normal completions from lost holders.
Run a fresh disposable remote command from Ultraviolet to Vermissian, then retrieve the same
execution by ID. Check revision, edited and untracked inputs and tag identity. This establishes
remote execution and receipt recovery. It cannot establish that every active session survived.
[`orrery-probe`](../docs/delivery/orrery-probes.md) checks these facts and compares the live sessions and results. The
owner runs it. A policy can only read the verdict that it recorded.

For v0.96.0, the remote tag pointed to `e6cd82b9f`, the configuration commit was `d93ee93c`,
and the cross-host receipt passed. There were no live session holders to exercise.

After a lost response inspect remote refs, the active profile, running executables and the
supervisor's recorded operation before deciding whether more work is needed. Never reissue a
tag or repeat an uncertain switch blindly. Confirm storage compatibility and restoration
authority before restoring an old system.

**Outstanding for unattended deployment.** Verify the independent recovery command, authorized
operator and owner notification route before replacing the controller. Ultraviolet's normal
alert path depends on the controller. The [delivery assurance Design](../docs/delivery/project-publishers.md)
describes the independent watcher. Its availability has not been established.
