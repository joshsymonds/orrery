# Publishing Orrery's source and its pin

[Delivery specification](../delivery.md) · [Worked example](project-publishers.md#worked-example--orrerys-own-releases) ·
Behavior of [`orrery-source`](../../.orrery/helpers/source/orrery-source), 25 December 2026.

`orrery-source` is a project helper. It turns an accepted Candidate into a signed release, moves the pin in `nix-config`
to it, and can take that pin back. The engine knows nothing about it. It builds, tests and activates nothing, and grants
nothing. [`orrery-release`](../../.orrery/helpers/source/orrery-release) lets Orrery's controller call it.
**The [shipping policy](../../.orrery/shipping.json) names neither, so nothing calls them yet.** That is the owner's decision.

## Calling it

```sh
orrery-source --bindings FILE OPERATION <request.json >reply.json
```

| Operation | Writes to a remote | Reply |
|---|---|---|
| `source` | No | A plan with the signed commit and tag |
| `pin` | No | A plan with the signed configuration commit |
| `reversal` | No | A plan with a signed commit that restores the earlier pin |
| `publish` | One push, at most | A receipt |
| `inspect` | No | The remote state compared with a plan, and for a pin the hosts at risk |

| Exit | `outcome` | Meaning |
|---|---|---|
| 0 | `confirmed`, or none for a plan or an inspection | Done |
| 1 | `stopped` | It was not safe or not permitted. `reason` says why. |
| 2 | `invalid` | The request or the bindings are malformed. |
| 75 | `unknown` | The remote state was not established. Call `publish` again with a new permit, or `inspect`. |

A call that ends without a JSON reply, such as a killed one, is `unknown` too.

The helper is one file and needs Python 3, Git and Nix, so its digest pins everything of its own that runs. Run an
approved copy from outside every checkout. It never runs code from the Candidate.

## Bindings

The host's owner approves this file. The request cannot change it, and a model does not write it.

A proposal's words cannot replace it either: `--bindings` may be given once, in either spelling, and an
abbreviation of it is refused. `orrery-release` and `orrery-source` both stop with `stopped` on a repeat.

```json
{
  "store": "/home/user/.local/state/orrery-source",
  "signers": ["0123456789ABCDEF0123456789ABCDEF01234567"],
  "source": {"remote": "git@github.com:example/orrery.git", "branch": "main"},
  "config": {"remote": "git@github.com:example/nix-config.git", "branch": "main", "input": "orrery"}
}
```

- `store` holds the helper's own bare copies of both remotes, the plans and the record of attempts. Plans can only be
  published from the host that has it. Keep it until the Release is settled.
- `signers` are full OpenPGP fingerprints or SSH fingerprints (`SHA256:…`). A valid signature by another key is refused.
- The host's Git configuration supplies the signing key, the author and access to the remotes. Credentials stay there.
  A command of the policy gets `HOME` and `PATH`, but no `GIT_*` variables, `SSH_AUTH_SOCK` or `XDG_CONFIG_HOME`. The
  signer and the remotes must therefore work from the files under `HOME` alone.

## Plans

`id` is chosen by the caller: letters, digits, `-` and `_`. The same request under the same ID returns the plan with the
objects signed the first time. Another request under that ID is refused. Changed inputs need a new ID.

**`source`**

```json
{"id": "r97", "candidate": {"repository": "/path/to/repository", "revision": "<commit>"}, "title": "Delivery assurance",
 "version": {"name": "v0.97.0", "reason": "New delivery behavior", "decidedBy": "shipper"}}
```

`decidedBy` is `owner` or `shipper`. A version that the remote already has is refused, never incremented. A Candidate
that contains main and has a bound signature is released as it is. Any other gets a signed merge onto main. A conflict
stops with its `paths`. The plan holds:

| Field | Use |
|---|---|
| `revision` | The exact commit to accept, before `publish` |
| `refs` | For each ref, the `expected` value (`null` is absent) and the `desired` one. This is the transition to freeze. |
| `integrated` | `false` when the revision is the Candidate itself, so its acceptance applies. Otherwise the revision needs its own. |
| `changedSinceCandidate` | Paths that differ from the Candidate: what its checks have not seen together. Empty for a merge that only adds a signature. |
| `signatures` | The bound identities that signed the commit and the tag |
| `version` | The decision, with the `previous` version on main |

**`pin`** takes `{"id": "p97", "source": "r97"}`. It is refused until the remote has the whole source release. Nix resolves
the tag in a clean checkout. The plan is made only if the lock names the released commit, one line of `flake.nix`
changed, and every other input resolves as before. `pin` in the plan has the version and revision `from` and `to`.

**`reversal`** takes `{"id": "u97", "pin": "p97", "reason": "The canary failed"}`. It takes the pin's own change back on the
current head, so later configuration changes stay. It is refused when the head no longer has that pin. The source
release and its version stay published.

## Publishing

```json
{"plan": "r97", "permit": {"operation": "<operation ID>", "effect": "source", "refs": {"…": "as in the plan"},
 "notAfter": 1798250000000}}
```

The controller creates the permit when it dispatches, after its own checks of grants, holds, windows and acceptance.
`refs` is the transition it saved with its intent, and `effect` is the plan's: `source`, `pin` or `reversal`. A permit
for the pin therefore never covers its reversal. `notAfter` is in Unix milliseconds and is read just before the push.

The helper reads the remote, compares it with the plan, checks the permit and the signatures, and records the attempt.
Then it moves all refs in one atomic push, each only from its expected value. A remote without atomic pushes is refused.
It reads the refs back in every case.

| Remote `state` | Meaning | `publish` |
|---|---|---|
| `expected` | Nothing was published | Pushes, if permitted |
| `published` | Every ref has the desired value | `confirmed` without a write |
| `advanced` | Later commits are on top, and the tag is ours | `confirmed` without a write |
| `partial` | Some refs moved and some did not | `stopped`. The rest is never pushed separately. |
| `drifted` | A ref has a third value | `stopped`. Prepare a new plan on the new base. |

A receipt has `operation`, `plan`, `effect`, `revision`, `refs`, `observed`, `state`, `outcome` and `dispatched`, which says
whether this call started a push. `observed` includes the commit a tag peels to. A confirmed receipt has an `origin`:

- `written`: this call's push succeeded.
- `reconciled`: the refs are there after an earlier attempt or a lost reply.
- `preexisting`: they were there, and no attempt from this store is on record.

**A lost reply is safe to repeat.** The remote compares the old values, so the same plan cannot land twice. A push that
outlives a killed helper keeps the store locked, and the next call waits for it. If a confirmed plan is later found
undone on the remote, it is not published again.

## Hosts at risk

```json
{"plan": "p97", "hosts": {"vermissian": "<revision it runs>", "ultraviolet": "<revision it runs>", "gnomon": null}}
```

`inspect` of a pin reports what the head pins now (`current`), whether that is this plan's version (`live`), and in `atRisk`
the named hosts that an ordinary system switch would move to it. A host with an unknown revision counts. The caller
supplies the running revisions, because the helper contacts no host. Keep the warning while `live` is true and the
rollout is stopped. A confirmed reversal, or any later pin, ends it.

## Binding it to a Release

`orrery-release --bindings FILE COMMAND` reads the operation from the `ORRERY_*` variables that a
[guarded operation](guarded-operations.md#what-the-projects-command-receives) gets. It makes the plan and the permit, and
publishes. `notAfter` is `ORRERY_START_BY`. The operation's identity names the plan, so a repeated call finds the first
plan and its push. It has the exit codes above.

| Command | Changes, exactly | Use |
|---|---|---|
| `suitable REVISION`, `prepare PROPOSAL` | Nothing remote | The policy's [`integrator`](shipping-acceptance.md#a-commit-that-the-project-prepared): whether a bound signer signed the commit, and the signed commit for a proposal |
| `source TITLE REASON` | `git-ref:main` and `git-ref:vX.Y.Z`, both to the accepted commit, the tag from `absent` | Publishes both. `--decided-by owner` before the command records who chose the version. |
| `pin` | `pin:orrery`, from one source revision to another | Pins a release. This host's own plan is used when there is one. Otherwise the release is adopted from the remotes, which must hold a version tag that names the commit and is signed by a bound signer, the commit signed by a bound signer, and the commit on main. |
| `unpin REASON` | `pin:orrery`, back | Takes the pin's own change back in a new commit. Later configuration changes stay. A pin that another writer made is adopted from the configuration remote, when the first commit of the run that pins it is signed by a bound signer and its parent pins the earlier revision. |
| `read main`, `read tag vX.Y.Z`, `read pin` | Nothing remote | The commit that main or the tag names, or that the configuration pins. An absent tag prints nothing. `read main` also copies main to `refs/remotes/release/main` of the project's repository, and so does a confirmed `source`. |

**A retry** of `pin` or `unpin` under the same operation finds the latest plan of that operation. It gets a new plan only
when all of these hold: nothing was pushed by the earlier plan (none of its refs holds its desired value), the remote
has moved on (its state is `drifted`), the plan was not confirmed, and the pin still has the revision that the
operation expects. A plan that was pushed, or is still valid, is reused as before.

The identity of the pin is the pinned revision, not the configuration commit. A plan can state it before the commit
exists, and `unpin` is a real restoration on a configuration that has moved on. Its action is `restore`, which a grant to
publish never covers.

A policy for Orrery could look like this. The disposable journey uses the same shape. **It is an example. The owner has
to approve the signer, the bindings file and each effect.**

```json
{
  "base": "refs/remotes/release/main",
  "integrator": {"command": [".orrery/helpers/source/orrery-release", "--bindings", "FILE"], "timeoutSeconds": 120},
  "stages": [{"name": "canary", "destinations": [{"path": "service:vermissian", "publisher": "guarded-transition"}]}],
  "bindings": [
    {"id": "source", "command": [".orrery/helpers/source/orrery-release", "--bindings", "FILE", "source"],
     "enforces": true, "synchronous": true, "repeatable": true,
     "writes": [{"kind": "git-ref", "id": "main", "action": "publish"}, {"kind": "git-ref", "id": "v*", "action": "publish"}]},
    {"id": "pin", "command": [".orrery/helpers/source/orrery-release", "--bindings", "FILE", "pin"],
     "enforces": true, "synchronous": true, "repeatable": true,
     "writes": [{"kind": "pin", "id": "orrery", "action": "publish",
       "exposes": [{"resource": "service:ultraviolet", "how": "an ordinary system switch"}]}]},
    {"id": "unpin", "command": [".orrery/helpers/source/orrery-release", "--bindings", "FILE", "unpin"],
     "enforces": true, "synchronous": true, "repeatable": true,
     "writes": [{"kind": "pin", "id": "orrery", "action": "restore"}]},
    {"id": "published", "command": [".orrery/helpers/source/orrery-release", "--bindings", "FILE", "read"]}
  ]
}
```

Create `refs/remotes/release/main` once with `read main`. Without it the policy's `base` cannot be read and all work
waits. If main moved after a proposal, `source` stops and pushes nothing. Reading main then shows the queue the new base,
and the work is combined and accepted again.

## What a caller must do

1. Freeze the plan's `refs` and `revision`, and establish acceptance of that `revision`, before giving a permit.
2. Decide on a hold, a revoked grant or a closed window before dispatch, and keep `notAfter` short. The helper cannot
   see a hold that lands after dispatch.
3. Keep receipts, partial ones too. Ask for a separate decision before a `reversal` is published.
4. Start hosted checks after a confirmed `source`. They do not delay the pin.
5. Let one host publish. The lock covers one store. Across hosts only the remote's comparison protects the refs.

## Evidence and limits

`internal/integration/delivery_source_test.go` runs the helper with real Git, Nix and signatures against disposable
remotes that count pushes. It covers a single Candidate, a moving main, refused permits, a replaced helper, interruption
around each push, drift, and a reversal followed by an ordinary switch.

On 25 December 2026 it was also compared with the real v0.96.0 pin, in disposable clones with a test signer. Its commit had
the same tree as the operator's `d93ee93c`, and its reversal had the tree from before. That comparison was made after the
helper was written, and is not a test.

- A switch in those tests evaluates the configuration and reads the revision it would install. No NixOS system is built.
- `internal/integration/delivery_release_test.go` runs `orrery-release` through a private daemon: a signed combination, its
  own Review, the push, the pin, a failed canary, the warning and the separately permitted way back. Its hosts are files.
  `TestReleaseAdapterAdoptsPublishedRelease` refuses an unsigned tag, a commit beside main and a commit by an unbound
  signer, adopts a release that another writer published, and takes its pin back after the store's plans are gone.
  `TestReleaseAdapterReplansUnpushedPin` kills a pin before its push, moves the configuration, and retries under the
  same operation. It pushes once, and a repeat writes nothing.
- The remote compares old values for one push. If another writer moves a ref and moves it back, that is not noticed.
- Nothing prunes the store.
