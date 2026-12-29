# One-time host transfer from v0.107.0

Run `transfer.py` once per session host, including the controller's node. It needs Linux, Python 3.10+,
the service user's UID and process and mount namespaces, readable `/proc`, local working flock and
`renameat2(RENAME_EXCHANGE)`. It never controls services, issues SQL, changes a locator, sends a holder
command beyond Hello, or installs anything in Vada. Keep the tool and receipt private.

**The clean switch uses no temporary links.** The default `apply` refuses any live holder before
creating the journal or destination. Leave switching controllers running until their work finishes.
The explicit `apply --fenced --preserve-live` mode exists for separate rehearsals with detached
processes. It uses temporary links and cannot move a running MCP client to a different endpoint.
It is outside the clean switch. Both modes require an independent observer and recovery route.

## Before fencing

* Inventory every host, stable host name, session ID and generation, provider thread, outstanding prompt
  and write IDs, follow replay offset, and holder and child PID/start pair. Keep these IDs and offsets in
  the separate controller transfer. Resolve any automatic step resume in progress first, since the
  prompt ID namespace changed. Keep pinned packages, configuration and consistent private backups.
* Drain registered step worktrees, scheduled work and durable commands through their normal owners.
  A copied Git worktree loses its registration. A copied command lease cannot fence a running worker.
  A changed Delivery root inode invalidates outstanding placements. Require terminal receipts collected,
  no pending recovery, and no work referencing old absolute paths, including queued fleet operations.
  Never manufacture a receipt or retry a command to clear a refusal.
* **Live process continuity has limits.** An inherited `ORRERY_SESSION`, hooks, tools and MCP command
  lines still use the old environment and RPC names. A filesystem transfer cannot update those processes.
  Let turns needing old tools or control requests finish first. Resume them on the new launch using
  their stored identity. If uninterrupted old client calls are required, defer the switch. Keep the old
  packages and home paths available to running children. Check provider-specific resume and quota handling
  separately, including any absolute rollout paths in the native thread index.
* Both generations need a coordinated restart fence across the entire fleet. Confirm scoped shutdown
  detaches sessions and leaves the original user scopes running. Plain shutdown that stops children
  cannot preserve live work. Fence automatic restarts and new work, then quiesce controllers, nodes,
  writers, gateway, serve, ledger replication, CLI and configuration writers. Leave holders and their
  children alone. Do not reboot. The socket check covers default names in state and runtime only.
  Check custom endpoints and activation mechanisms independently. The old and new fleet RPC paths differ.

## Offline sequence

Use the actual absolute XDG parents of the service account. The state and runtime destinations must be
absent. Run this **before** provisioning PostgreSQL files in the new state directory. Supply
`--managed-config` to both plan and apply if a complete, reviewed `$config/vada` was provisioned separately
(for example by Home Manager). Otherwise it must be absent and the old config is copied.

```bash
umask 077
state="${XDG_STATE_HOME:-$HOME/.local/state}"
config="${XDG_CONFIG_HOME:-$HOME/.config}"
host=(python3 -B scripts/migration/host/transfer.py --state-home "$state"
      --config-home "$config" --runtime-dir "${XDG_RUNTIME_DIR:?}")
"${host[@]}" plan
# Compare with the independent inventory before proceeding.
"${host[@]}" apply --fenced
"${host[@]}" verify
```

Inspect the printed inventory and `$state/.vada-handoff/receipt`. Compare **every** session against the
controller snapshot, including hosts with no recorded holders. A directory scan cannot detect a missing
directory. Each required cursor must lie between the retained start and end inclusive. The spool may grow
while detached. A new exit needs its complete spool and reconciliation of the outstanding prompt.
A refused or ambiguous handoff must stay fenced.

* Cold copies preserve the fleet started/done records, checkout hints, Delivery profiles and settled
  spools, SQLite ledger and sidecars, notices, push registrations, archives, tabs, traces, inactive
  provider homes and ended holder data. The tool compares copied state bytes. Review config, routing,
  roles, tool names, roots and Gradle settings separately. It does no string substitution in opaque data.
  External absolute links such as the Codex login link are preserved without copying credentials from
  their targets. Reprovision relative or old-tree links explicitly. Review all retained entries. The
  Gradle state cache stays with old children and the new node rebuilds its own. PostgreSQL, historical
  stores and unknown state stay untouched. Service sockets are recreated by the new services in fresh
  runtime space. No socket forwarding is installed.
* In the optional live rehearsal, a v2 holder checks its **old** lock name every second and exits if that inode disappears. Each
  live session directory trades places atomically with a temporary link pointing to its new path.
  Vada gets the real directory, socket, lock, PID record, nonce and growing spool. The old process
  sees the same lock without a rename gap and can still publish its exit. While any holder is live,
  existing provider homes move the same way so history and SQLite writes have a single owner on disk.
  No original live tree is duplicated. Never use a copy or two ordinary renames as a fallback.
* Before authorizing writes, verify all hosts and the independent controller transfer. Run
  `"${host[@]}" seal --fenced` on every host under the common fence. Treat the **first** seal as the
  fleet-wide point of no return. Only after all seals may the coordinator permit Vada writers.
  Check that the ordinary node follow adopts the same processes at the stored offsets, replays any
  detached exits and settles each pending write and answer exactly once. Verify fresh provider resume,
  host identity and stale scopes. A successful Hello alone proves none of those results.

## tmux state

Inventory every server socket independently, including private ones. Under the common fence,
keep the servers up and suspend hooks, plugins, pane creation and option writers. Preserve a
private snapshot of the options. On each server run `python3 -B scripts/migration/host/panes.py
"$absolute_socket" plan` before staging. Require no existing destination options. Use the same
command with `stage --fenced` to copy and read back session directories and pane options,
including IDs. The tool refuses conflicts and leaves unrelated options alone. Repeat an interrupted
stage while fenced. Before any host seal, `rollback --fenced` reverses staging. After all seals,
run `retire --fenced` to verify and remove the source keys before permitting Vada writers.
Repeat an interrupted retirement forward. Load the new plugin and verify existing pane identities
after reconnect. Do not restart a server to resolve a mismatch.

## Recovery and retirement

Before any seal or possible new writer, with uninterrupted fencing, use `"${host[@]}" rollback --fenced`
on each affected host. This works from `copying`, `moving` or `ready`, including interruption between
exchanges. It returns the original live directories by inode and removes only the exchange placeholders.
Keep all copied trees and receipts for inspection. Verify the old paths, PID/start pairs, spools and
independent database handback before restarting the old stack. If interrupted, inspect the receipt
and repeat rollback while still eligible. A journal without a first receipt predates any exchange.
A second apply refuses occupied paths. Quarantine returned copies separately before a fresh attempt.
After writes become possible preserve both sets of assets and reconcile forward. Reverting to stale
copies would lose acknowledgments and risk duplicate work.

Vada derives a different scope name from the preserved nonce. Track each
`orrery-hold-SESSION-NONCE.scope` independently until the exact old holder and child exit and all
remaining descendants are accounted for. Never stop scopes by glob. Confirm no old path users or
provider indexes still require temporary links, including after a native thread resume. Then run
`"${host[@]}" finish --drained`. It refuses a surviving original PID/start pair and unlinks only the
recorded temporary paths. Retry after interruption. Archive the old assets and receipt under the
operator's retention policy. No runtime alias remains.

## Synthetic checks

```bash
export GOMAXPROCS=3
python3 -B -m unittest discover -s scripts/migration/host -p '*_test.py'
go test -timeout=45s -count=1 ./scripts/migration/host
```

To use the actual tagged holder with today's Vada reader, run from the checkout root with the tag available.

```bash
(
  set -euo pipefail
  export GOMAXPROCS=3
  tmp=$(mktemp -d)
  trap 'rm -rf -- "$tmp"' EXIT
  git archive v0.107.0 go.mod go.sum internal/holder internal/gen/orrery/holder \
    internal/engine/proc internal/engine/transport internal/engine/wire | tar -xC "$tmp"
  mkdir -p "$tmp/scripts/migration/host"
  cp scripts/migration/host/transfer_test.go "$tmp/scripts/migration/host/"
  (cd "$tmp" && go test -c -o "$tmp/fixture" ./scripts/migration/host)
  VADA_HANDOFF_FIXTURE_BINARY="$tmp/fixture" go test -timeout=45s -count=1 ./scripts/migration/host
)
```
