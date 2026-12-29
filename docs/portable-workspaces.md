# Portable Git workspaces

[The portable package](../internal/portable/portable.go) moves repository content through
`hostexec.Host`. It has no placement policy. The caller authorizes both locations, stops
writers and keeps the source stable until the operation returns. Supply clean absolute
repository roots. For a session in a subdirectory, first resolve the Git root on the
source host, then apply the original relative path with its exact case on the destination.

## Copy a workspace

Choose a fresh deterministic destination for this placement attempt. Its parent must
allow a private sibling directory on the receiving node. Keep it outside existing
checkouts. Use the same destination when reconciling a lost response.

- A full commit ID selects that commit and its reachable history.
- An empty revision selects HEAD and captures two extra Git trees. One records the
  index. The other records the working files, including nonignored untracked files.
  A temporary index and object store keep this operation out of the source index,
  refs and permanent objects.
- Both forms copy tags pointing at the selected commit or its ancestors. Lightweight
  tags keep their targets. Annotated tags keep their exact Git objects, including
  signatures. Release checks using `git tag --merged HEAD` can run offline. Tags
  from later or unrelated history stay behind.
- The receiver creates a standalone repository with detached HEAD. It checks out
  the working tree, restores the index, verifies the three IDs and tag set, and checks history
  connectivity. It then publishes the directory with a same-parent no-clobber move.
  No origin, branch names, hooks, personal configuration or credentials are installed.

An existing destination must have the private Git metadata marker and reproduce the
same snapshot. A changed checkout or an independent clone, even one at the right
commit, fails verification. Leave it alone and reconcile the placement before choosing
a new destination. A caller that already started a new writer must use its own durable
record of that transition.

For a verified copy that is about to change hands, `RefreshTags` compares the reachable tag names
and object IDs at the selected revision. It adds missing tags in one Git transaction and records
the source manifest for cleanup. A name already bound to another object blocks the transaction.
Other refs, HEAD, the index and files stay in place. A normal `Copy` retry still requires an exact match.

## Retain work

Pass a full commit ID to `Retain` and an existing target repository. After checking
that the history is present, it creates `refs/orrery/retained/<commit-id>`. The operation
leaves HEAD, tags, the index and working files alone. Repeating it repairs a missing ref.
An occupied ref naming a different commit fails the update.

## Transport and recovery

The receiving host can already have a clone at the source root's absolute path.
When its agent allows that path, a shared ancestor can be packed locally into the
fresh repository. This reads the clone without updating its refs or checkout. A
missing, inaccessible or incomplete seed permits a full transfer. Retention uses
the receiving repository itself as the source of common history. Neither operation
requires shared storage, a fetch from origin or a permanent object alternate.

Git plumbing runs through fixed command-scoped aliases with positional arguments.
The nodes need Git, sh and standard Linux utilities including GNU-compatible awk
and mv. The controller relays packs in addressed 512 KiB blocks through Git stdout
and stdin. File lists and tree comparisons stay on each node. The block size bounds
the payload of a call, with no total pack size limit imposed by the package. Allow
disk space for intermediate packs and the checkout. Git verifies each received pack.

Cancellation propagates through host calls and Git process groups. After a disconnect
or cancellation, retry with the same inputs. A retry starts any unfinished transfer
again. A crash or cancellation can leave private scratch directories called
`orrery-<random>` in Git metadata or `.orrery-<random>` beside the destination.
Cleanup is best effort because a disconnected node can wait indefinitely. Only remove
a scratch directory once its transfer is known to have stopped.

## Scope

The snapshot preserves Git contents, executable bits and symlinks. Ignored untracked
files, empty directories, special files, ownership, timestamps and extended attributes
are outside the snapshot. Use compatible Git configurations and filesystems on the
nodes. Git must be able to write temporary metadata on both sides.

Shallow history and gitlinks in the selected trees are rejected. Local edits require a
working tree with a normal index. Conflicts, skip-worktree, assume-unchanged,
intent-to-add, unfinished merges or rebases, external filter attributes, ident,
working-tree encodings and line-ending conversions Git flags as irreversible fail
visibly. Resolve those conditions on the source before moving the session.

Run `scripts/in-devenv -c 'go test -race -v ./internal/portable'` for the isolated
two-agent relay, restart and failure scenarios and the local seed measurements.
