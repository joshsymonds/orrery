# Project environments and durable execution

A Director can ask for every failed check once and end the turn. The Design keeps the work owed.
A controller restart can then recover the first result and start the second check without another
model call. [State](state.md) defines the mandate, [interfaces](interfaces.md) describes the
participants and [evidence](evidence.md) explains how to judge a result.

## Approve the source

Save drafts freely. First authorization selects the local source checkout named by the agreement.
Orrery identifies its host, Git common directory and worktree administrative directory, including
their filesystem identities. It looks for an approved profile there, an explicit host selection
or a local compatibility command. Without one, the owner gets one prerequisite. Work stays queued.
Inspect the proposal and configure the Design on the private session socket.

```sh
echo '{"designId":"list","part":"environment"}' | orrery delivery inspect
echo '{"designId":"list","generation":1,"operationId":"plain","environment":{"activate":"host"}}' | orrery delivery control
```

For a plain source you can also set `git config --local orrery.environment host` before commissioning.
Run the following kind of control from the selected project context to register exported values.
Use only test-scoped values appropriate for everyone who can run project code.

```sh
orrery delivery control <<'JSON'
{
  "designId":"list", "generation":1, "operationId":"provision-2",
  "environment":{
    "activate":"direnv", "export":["GOFLAGS"],
    "files":[
      {"source":".env.local","destination":".env.local"},
      {"source":".env.test","names":["TEST_REGION"],"optional":true}
    ],
    "dependencies":[{
      "inputs":["package.json","package-lock.json"],
      "prepare":["npm","ci","--prefer-offline","--no-audit","--no-fund"],
      "outputs":["node_modules"]
    }]
  }
}
JSON
```

The CLI supplies named values over the owner connection. The controller snapshots files at the source.
A file with names supplies only those dotenv entries, parsed as literal data with simple outer quotes.
A file without names is written exclusively, mode 0600, at an ignored, untracked path with existing
parents. Optional absence is recorded. Paths must stay within the checkout without symlink traversal.
Never send secrets as arguments, recipe text, scripts, prompts or evidence. The public recipe describes
the grant. Protected versioned bindings live under the controller's Delivery state directory in
`profiles`. Preserve that directory and `commands` across upgrades. Restoring a missing version or
approving a new one is an owner operation. A conversation can use a registered profile.

An owner may select a tracked JSON recipe with `recipe` and supplement it with local options.
Review it before approval. Explicit scalar settings override the recipe and lists append. Declare every
additional activation script in `inputs`. Approval pins tracked activation bytes at the source HEAD or
the exact `approvedRevision` chosen by the owner. Compare a changed input with
`git diff APPROVED TARGET -- PATH` before granting trust. A proposed edit cannot expand its own grant.

| Selection | Resolution in the target checkout |
|---|---|
| `host` | Reduced host tools. Import source-local `orrery.checkSetup` under `sh -ec` when configured. The profile records its origin and digest. |
| `flake` | Use system `nix develop` with the selected `shell` and no lock update. Check flake.nix and flake.lock. |
| `devenv` | Use system `devenv shell` with the approved devenv.nix, devenv.yaml and devenv.lock. |
| `direnv` | Check .envrc and conventional flake and devenv inputs. Supply declared files and use `direnv export json`. The host must authorize the target. Orrery never runs allow. |

The worker reduces the inherited environment, sets checkout and temporary paths, activates the
project and applies explicit exports. Conflicts and protected control names are refused. System
builders and substituters provide closures. Store references visible in the environment get
temporary roots. A missing tool, unsafe input, denied activation or failed preparation reports
the prerequisite. Fix the problem and send the approved configuration with a fresh operation ID.
That resumes pending work. An active command keeps its version. A new approval becomes the default
for subsequent Designs from the same source.

Engineer and Implementer trees, independent Reviewer trees, clean checks and agreed-base comparisons
each get their own inputs. A dependency command runs when its declared outputs are missing. Verify
outputs, HEAD and cleanliness before handing off the tree. Installation must leave only ignored
outputs. Keep credentials out of derivations and the store. An authorized process can disclose what it
reads. Same-user processes share access to the account. This is no sandbox. Only local execution is
supported. No binding is sent to another host, a model provider or a publication destination.

## Request and follow work

Use the same action on the owner CLI or in an authorized Director or Engineer's `delivery_act`.
Select Candidates or use `"candidates":[]` for all in scope. With an empty list you can supply
specific failed `observations`. The private owner CLI also accepts `{}` for all failures.
Use a new operation ID for a new decision. A replay returns the frozen membership.

```sh
echo '{"designId":"list","generation":1,"operationId":"fix","retryChecks":{"candidates":["fixed"]}}' | orrery delivery control
echo '{"designId":"list","part":"batch","id":"fix","await":true}' | orrery delivery inspect
echo '{"designId":"list","part":"attempt","id":"check/fixed/0/r4","cursor":0}' | orrery delivery inspect
```

The single owner `retry` and role `retryCheck` take a failed Observation ID. A batch lists pinned
revisions, attempts, joins, preserved passes and exclusions. Invalid explicit targets reject the
whole operation. Equal command strings have distinct occurrence numbers. Overlapping requests for
one failure subscribe to its retry. `stopBatch` withdraws interest. To stop the physical command
use owner `stop` or authorized role `stopAttempt`. A stopped attempt cannot pass.

The controller drains submission order with one active check per Candidate. An unmet prerequisite
blocks dependents. A failing command completes its obligation and leaves its check unsatisfied.
Other slots continue. Inspect counts, outstanding IDs and conditions by batch or inspect an attempt
by ID. A condition has a reason, transition time and source. An absent boolean means unknown.
Observed generation identifies the assessed intent even during execution. Await returns immediately
for recorded outcomes and actionable waits. There is no synthetic event to register.
The final decision still requires all applicable passes and independent favorable Review.
A retry replaces only its own effective Observation. Use a new Candidate for changed assembled
inputs. A provisioning repair preserves applicable passes and Review. When changing a profile with
active checks or preserved passes, inspect their inputs first. Include `preserveChecksFrom` at
the top level of the owner control with the current environment version only when these results
remain applicable. Incompatible build inputs require a new Candidate. Publication remains separate.

Use role `capture` to run a project command with the approved environment. Workspace captures record
actual HEAD and dirty limitations. An Engineer can set `revision` to the agreed base. Set `async`
to return after durable submission. Inspect or await the operation ID with `delivery_inspect`.
A cursor counts Unicode characters of the bounded redacted output. A live preview can lag.
Fresh runs are the default. Only explicitly shareable base comparisons under an approved `share`
profile can join equivalent active work in the same scope. Each consumer retains its operation ID.
The linked attempt names one physical execution and Observation. Access is checked on each read.

The versioned manifest records revision, tree, relative directory, arguments, platform, binding
version, available dependency identities, store paths and execution limits. Mutable tools, external
effects and dirty inputs limit equivalence. No completed-result lookup, eviction or fleet cache runs.

## Recovery

The controller commits the intent and a reference to the private host request before dispatch.
When configured, the holder scope launcher gives each command its own systemd user scope.
The local worker inherits an exclusive lease across spawn. A persistent acceptance marker fences
duplicate starts. The worker owns cancellation, the process group and the absolute deadline across
checkout, preparation and execution. Queue delay is separate. It retains bounded output and a
terminal receipt independently of the client and controller. Recovery can follow the lease, collect
a receipt once or report uncertainty. Inspect possible effects before requesting a fresh attempt.

Startup and periodic scans reconstruct pending work even after a lost wake. The Design transaction
records results, batch progress and due notices. Another scan can dispatch the next obligation.
A pause holds new work. Supersession and closure withdraw obsolete work. A late receipt stays with
its original subject. Delivered ends the mandate including wakes.

Existing Design records and operation receipts remain readable. The protobuf additions need no SQL
cutover. A pending legacy single retry retains its target. A legacy running check without a verifiable
receipt becomes uncertain or stopped. Historical captures are never replayed to invent an outcome.
See the [journey evidence](durable-execution-evidence.md) for coverage and limitations.

## Preparation recovery

A failed checkout or setup records the revision that is waiting, its receipt and a notice for
the owner and the responsible Engineer on a Candidate. Other revisions can proceed. Each new
preparation has a separate directory. Inspect a dirty failed tree before removing it. A stopped
initial check occupies its slot with a stopped outcome, so recovery uses an explicit retry.
Restoring the exact missing binding resumes work on the next scan. Changing the grant needs
another approval. With unchanged bindings and recipe, approving an activation change preserves
previously approved complete input sets for base comparisons. Approval never combines pieces
of different sets. Output filtering masks longer bindings first and treats values of up to
three bytes as whole tokens. Avoid printing private data, including transformed values.

Bounded Review keeps its own assignment and capture limits. A Reviewer can inspect the
Reviewer's own capture and current mandatory results on that Candidate. Peer work and batch
controls remain outside that grant. Each capture inherits the assignment deadline. During
discovery a failed check waits for the Review handoff before requesting an Engineer. A decision
waiting for checks can continue after a repair without repeating discovery.
