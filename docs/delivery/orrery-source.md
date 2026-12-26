# Publishing Orrery's source and its pin

[Delivery specification](../delivery.md) · [Worked example](project-publishers.md#worked-example--orrerys-own-releases) ·
Behavior of [`orrery-source`](../../.orrery/helpers/source/orrery-source), 25 December 2026.

`orrery-source` is a project helper. It turns an accepted Candidate into a signed release, moves the pin in `nix-config`
to it, and can take that pin back. The engine knows nothing about it. **Nothing calls it yet, and the
[shipping policy](../../.orrery/shipping.json) is unchanged.** It builds, tests and activates nothing, and grants nothing.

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
- The binding to Orrery's controller, its grants and its alerts does not exist yet, so nothing here shows that a real hold
  or alert reaches this helper.
- The remote compares old values for one push. If another writer moves a ref and moves it back, that is not noticed.
- Nothing prunes the store.
