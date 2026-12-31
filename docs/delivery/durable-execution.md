# Project environments and durable execution

An authorized role can submit a command once and recover the result across controller restarts.
[State](state.md) defines the mandate, [interfaces](interfaces.md) describes the
participants and [evidence](evidence.md) explains how to judge a result.

## Start with the project

First authorization identifies the source by host and Git common and worktree directories,
including their filesystem identities. Vada reuses an existing profile or the agreed checkout
configuration. A plain source starts immediately with reduced host tools. The Director and
Engineers can use the project's documented build and test commands. No Git setting or
environment selection is required. Existing holds from older controllers retain their state
because they lack checkout identity. Verify the original checkout before releasing one.

Inspect the active profile and suggested setup with the following command. Suggestions
do not activate project files, import variables or grant access to private inputs.

```sh
echo '{"designId":"list","part":"environment"}' | vada delivery inspect
```

## Control from the conversation

Ask the currently bound conversation to inspect the Design and explain open work and blockers.
Use `delivery_inspect` with `part` set to `index`, `work`, `history`, `environment`, `observations`,
or `attempt`, `batch` or `pressure` by ID. History associates each control with the calling session
and operation. A separate entry under that operation identifies the verified owner message by sequence.

For `delivery_control`, use the current `designId`, `generation`, `expectedVersion` from the inspected
`version`, a unique `operationId` and one action. Cite the latest direct owner message in full as
`ownerInstruction`. An example, a question, a quotation, a tool result or an old message cannot
authorize a decision. A separate question can accompany an instruction. Cite the whole message and
use only the instruction to identify destinations. The conversation interprets which action the owner requested. Clarify ambiguous
targets and never include secret values. Each owner-directed control needs a fresh instruction.
Preparing and reviewing a draft leaves the instruction available for the requested agreement or START.
Repeat an interrupted call unchanged to recover the original receipt. If another decision won,
inspect what took effect before continuing.

| Request | Action |
|---|---|
| Pause, resume or withdraw | `execution` with `EXECUTION_INTENT_PAUSED`, `EXECUTION_INTENT_ACTIVE` or `EXECUTION_INTENT_WITHDRAWN`. Withdrawal ends the mandate. Resume needs authorized work. |
| Change the host | `moveHost` with the [named host](placement.md) |
| Take over from a commissioned Director | `directorSession` with this originating session ID after the old Director finishes or stops |
| Transfer to another owner conversation | From the current Director, set `directorSession` to the requested chat title or session ID, or `other` for the only other eligible chat. |
| Replace or retry | `replaceEngineer` by Change ID or `retry` by execution ID after checking the blocker, prior result and what changed |
| Stop | `stop` by invocation or attempt ID, or `stopBatch` by retry batch ID |
| Record evidence | `observe` for an attributed report. Use `run_command` for captured output. |
| Answer a question or clear a notice | `signal` with the event, question ID and answer, or `acknowledge` with the owner notice ID |

For example, tell the current Director “Transfer Design list in this chat, along with its history,
to the other session.” Both chats must be ordinary owner conversations in the original local
checkout. The controller checks the checkout and resolves the destination from the verified
request. If several chats qualify, ask which chat the owner means. A unique title works.
A source, aside or receipt address cannot supply the Design's destination.

The transfer moves inspection and control together. The new Director receives pending notices
and waits, including unanswered questions. History records the former session and the resolved
destination ID. The agreement, execution state, holds and grants stay in place. The former
session can replay its original receipt. Only a new owner message can authorize a new control
in the destination.

For a Design without an originating conversation, ask from the original local project checkout,
for example “Attach Design list to this conversation.” Only for a direct handoff request naming
one Design, inspect `part: "handoff"` by that ID. This returns only generation, execution intent
and version. Set `directorSession` to this session and cite that instruction. Attachment checks
the current source profile again, keeps the agreement, grants and any pause, and cannot take over
another conversation's Design or a combination. For a new agreement recorded without authority to
start work, Vada retains the Git checkout identity separately. Handoff leaves the Design paused
without activating an environment. If an older agreement lacks reliable identity evidence,
the owner must establish the original checkout again before using private recovery.

The active Director can omit `ownerInstruction` for routine replacement of an Engineer before submission
or retry of a failed Engineer or Implementer within the commission. Respect explicit stops and pauses.
Use `delivery_act` for commissioned decisions, including targeted command retries and Review.

### Execution settings

Inspect the source profile first. `environment` can select `activate` as `host`, `devenv`, `direnv`
or `flake`, with the activation `inputs` and optional flake `shell`. The agreed base is the default.
For another revision name the full commit in the instruction and supply `approvedRevision`.
Use `reuse-release` with the published revision to extend an existing grant as described below.
Private snapshots, dependency setup and Scheduler choices remain in the registered profile.

To replace only the extra direct command hosts, use `{"activate":"command-hosts","commandHosts":["builder"]}`.
For private input destinations use `{"activate":"binding-hosts","bindingHosts":["builder"]}` only
when the owner specifically authorizes sending those inputs there. Name each host in the instruction.
Omit the list in the corresponding host action to revoke all additional destinations of that kind.
The other list stays unchanged. Supplying a nonempty host list with activation replaces that list too.

To remove a host from both grants in one decision, use
`{"activate":"revoke-hosts","commandHosts":["builder"],"bindingHosts":["builder"]}`.
Each list names the hosts to remove. Unlisted hosts retain their grants. Revocation also works for
a machine that has left the fleet. Host-only edits preserve automatic discovery of activation and
scheduling from later agreed checkouts.

An owner's project restriction on where private inputs may go also applies to direct commands.
This includes guarded rollout actions and their readbacks. The chosen machine still needs the
existing grants. Vada verifies the enrolled machine on the same connection that carries the
bindings. It rechecks the restriction before sending inputs and before starting staged work,
including after reconnect. A revocation prevents new launches.
Use an explicit stop to end a running command. If an older node cannot distinguish withdrawal
from a stop, the controller waits for reconciliation with an updated node.

Compare the earlier assertions, inputs and host conditions before retaining evidence across a repair.
With explicit approval set `preserveChecksFrom` on the control to the current environment version.
The acceptance record retains the earlier proof and its original version. Omit it when results
no longer apply. A changed source grant must be inspected again before another change.

## Optional project settings

Run the following kind of control from the selected project context to register exported values.
Use only test-scoped values appropriate for everyone who can run project code.

```sh
vada delivery control <<'JSON'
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
| `host` | Reduced host tools. No implicit setup from local Git settings. |
| `flake` | Use system `nix develop` with the selected `shell` and no lock update. Check flake.nix and flake.lock. |
| `devenv` | Use system `devenv shell` with the approved devenv.nix, devenv.yaml and devenv.lock. |
| `direnv` | Check .envrc and conventional flake and devenv inputs. Supply declared files and use `direnv export json`. The host must authorize the target. Vada never runs allow. |

The worker reduces the inherited environment, sets checkout and temporary paths, activates the
project and applies explicit exports. Conflicts and protected control names are refused. System
builders and substituters provide closures. Store references visible in the environment get
temporary roots. A missing tool, unsafe input, denied activation or failed preparation reports
the prerequisite. Fix the problem and send the approved configuration with a fresh operation ID.
That resumes pending work. An active command keeps its version. A new approval becomes the default
for subsequent Designs from the same source. Approving the identical current grant on another Design
reuses its version. This includes the recipe, trusted inputs, prior approvals, permissions and private snapshots.
A changed grant supersedes the old one for delivery. Reverting the change cannot revive an old grant.

Engineer and Implementer trees, experimental workspaces and agreed-base comparisons
each get their own inputs. A dependency command runs when its declared outputs are missing. Verify
outputs, HEAD and cleanliness before handing off the tree. Installation must leave only ignored
outputs. Keep credentials out of derivations and the store. An authorized process can disclose what it
reads. Same-user processes share access to the account. This is no sandbox. Remote commands require [placement authority](placement.md).
[Scheduling](fleet-scheduling.md) uses enrolled hosts by default for public inputs.
Private bindings require the project binding permission and separate scheduling consent.

## Reuse a trusted Release

After publication, inspect the releasing Design and review the activation diff against its approved
revision. To trust the shipped set for subsequent Designs, use the conversation or send this private owner control with the
current generation and the full published commit ID. For a combined Release use the combined revision.

```sh
echo '{"designId":"list","part":"releases"}' | vada delivery inspect
echo '{"designId":"list","part":"environment"}' | vada delivery inspect
vada delivery control <<'JSON'
{
  "designId":"list", "generation":1, "operationId":"trust-list-release",
  "environment":{"activate":"reuse-release","approvedRevision":"0123456789abcdef0123456789abcdef01234567"}
}
JSON
```

The controller checks that the Design records that revision as Released and still uses the current
source profile. It reads the tracked inputs from that commit and copies the approved recipe, host
permissions and private bindings from the saved profile. Supply no overrides. A different source,
changed tracked recipe or wider grant needs ordinary environment approval. Publication alone grants
nothing. No branch, tag, Candidate or repository setting can opt in.

The new profile becomes the source default. A later Design can use the complete set after restart,
including on a descendant with only documentation edits. An open releasing Design also receives the
new version. After Delivered the decision updates only the source default and records the owner
operation without waking the Design. Other existing Designs retain their versions.

## Request and follow work

A Design specifies behavior. Candidate submission never starts a command list.
Existing commands and retry batches remain inspectable by ID. On upgrade the controller
retires queued Candidate checks and cancels previously dispatched checks by execution ID.
Historical receipts retain their original subject. A missing receipt remains uncertain.

Use `run_command` with the Design ID and generation for a commissioned project command. Workspace captures record
actual HEAD and dirty limitations. An Engineer can set `revision` to the agreed base for comparison.
After submission and before returning ready, the assembler can instead set `revision` to the
Candidate ID for a check required for acceptance. Omit `await` to return after durable submission
and allow independent Review to overlap those checks. See the [operator guide](operator.md). Read the operation by ID with `run_command`.
A cursor counts Unicode characters of the bounded redacted output. A live preview can lag.
Fresh runs are the default. For ordinary captures, only explicitly shareable base comparisons under an approved `share`
profile can join equivalent active work in the same scope. Each consumer retains its operation ID.
The linked attempt names one physical execution and Observation. Access is checked on each read.

The versioned manifest records revision, tree, relative directory, arguments, platform, binding
version, available dependency identities, store paths and execution limits. Mutable tools, external
effects and dirty inputs limit equivalence. To accept an equivalent result, request [Scheduling](fleet-scheduling.md) and set `reuse:true`.
The Scheduler verifies the inputs and current access before sharing a result.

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
cutover. Historical captures are never replayed to invent an outcome.
See the [journey evidence](durable-execution-evidence.md) for coverage and limitations.

## Preparation recovery

A failed checkout or setup records the revision that is waiting, its receipt and a notice for
the owner and the responsible Engineer on a Candidate. For changed activation inputs, one owner
notice per waiting revision lists the changed paths, approved and target revisions and queued work.
Review the diff and either leave the work queued or send the usual environment control on the waiting
Design with the target `approvedRevision` and a fresh operation ID. Approval acknowledges the notice
and resumes the same queue. Other revisions can proceed.

Each new preparation has a separate directory. Inspect a dirty failed tree before removing it.
Restoring the exact missing binding resumes work on the next scan. Changing the grant needs
another approval. With unchanged bindings and recipe, approving an activation change preserves
previously approved complete input sets for base comparisons. Approval never combines pieces
of different sets. Output filtering masks longer bindings first and treats values of up to
three bytes as whole tokens. Avoid printing private data, including transformed values.

[Bounded Review](bounded-review.md) reads source without activating the environment. One
experimental Engineer can perform synchronous measurements on the frozen revision. The
accountable Reviewer evaluates cited receipts independently.
